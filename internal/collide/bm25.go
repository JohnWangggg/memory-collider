package collide

import (
	"math"
	"sort"
	"strings"
	"unicode"

	"github.com/johnwangggg/memory-collider/internal/skill"
)

// Stage 1.5 (需求规格): recall is per cluster, not per run. A run that
// recalls one skill set from every cluster's text and hands it to every space lets
// one loud cluster crowd out a quiet one, and lets a cluster's candidates leak into
// another space's payload. BM25 over each cluster's own evidence is the ranking the
// research note specifies; the constants are its defaults.
const (
	bm25K1 = 1.2
	bm25B  = 0.75
)

// bm25Index is a small in-memory BM25 over skill documents. Documents are short
// (a skill's name, description, tags and body), so a term-frequency map per
// document is cheaper than any postings list.
type bm25Index struct {
	termFreq []map[string]int
	lengths  []int
	avgdl    float64
	idf      map[string]float64
}

// newBM25Index builds the index from already-tokenised documents.
func newBM25Index(docs [][]string) *bm25Index {
	index := &bm25Index{
		termFreq: make([]map[string]int, len(docs)),
		lengths:  make([]int, len(docs)),
		idf:      map[string]float64{},
	}
	df := map[string]int{}
	total := 0
	for i, terms := range docs {
		freq := make(map[string]int, len(terms))
		for _, term := range terms {
			freq[term]++
		}
		index.termFreq[i] = freq
		index.lengths[i] = len(terms)
		total += len(terms)
		for term := range freq {
			df[term]++
		}
	}
	if len(docs) > 0 {
		index.avgdl = float64(total) / float64(len(docs))
	}
	// The +1 inside the log keeps IDF positive even for a term every document
	// carries: the textbook form goes negative there, which would make a common
	// word actively penalise a good match.
	for term, count := range df {
		index.idf[term] = math.Log(1 + (float64(len(docs))-float64(count)+0.5)/(float64(count)+0.5))
	}
	return index
}

// score is BM25 for one document against one query, summed over unique query
// terms. A document that shares no term with the query scores 0, which is what
// keeps an unrelated cluster from selecting any skill at all.
func (index *bm25Index) score(doc int, query []string) float64 {
	if doc < 0 || doc >= len(index.termFreq) {
		return 0
	}
	freq := index.termFreq[doc]
	length := float64(index.lengths[doc])
	norm := 1 - bm25B + bm25B*length/index.avgdl
	seen := map[string]bool{}
	total := 0.0
	for _, term := range query {
		if seen[term] {
			continue
		}
		seen[term] = true
		tf := float64(freq[term])
		if tf == 0 {
			continue
		}
		idf, ok := index.idf[term]
		if !ok {
			continue
		}
		total += idf * tf * (bm25K1 + 1) / (tf + bm25K1*norm)
	}
	return total
}

// bm25Terms tokenises one text for BM25: lowercased Latin words of two or more
// characters, and CJK rune bigrams (需求规格 Stage 1.5). Bigrams are what
// makes Chinese recall work without a segmenter: 死锁 and 锁死 share nothing as
// words but 死锁 as a bigram matches exactly, and a single CJK rune is kept as its
// own term so a one-character query still has a token.
func bm25Terms(text string) []string {
	var (
		terms []string
		word  []rune
		cjk   []rune
	)
	flushWord := func() {
		if len(word) >= 2 {
			terms = append(terms, strings.ToLower(string(word)))
		}
		word = word[:0]
	}
	flushCJK := func() {
		if len(cjk) == 1 {
			terms = append(terms, string(cjk))
		}
		for i := 0; i+1 < len(cjk); i++ {
			terms = append(terms, string(cjk[i:i+2]))
		}
		cjk = cjk[:0]
	}
	for _, r := range text {
		switch {
		case isCJKRune(r):
			flushWord()
			cjk = append(cjk, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushCJK()
			word = append(word, r)
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return terms
}

// isCJKRune covers the unified ideographs and the extension-A block. Hiragana and
// Katakana are deliberately outside: they behave like words, not ideographs, and
// bigramming them would invent terms no skill document carries.
func isCJKRune(r rune) bool {
	return (r >= 0x4e00 && r <= 0x9fff) || (r >= 0x3400 && r <= 0x4dbf) || (r >= 0xf900 && r <= 0xfaff)
}

// skillDocument is the searchable text of one catalog entry: what a reviewer would
// say the skill is about, plus its body for the vocabulary the title omits.
func skillDocument(entry skill.Skill) string {
	var b strings.Builder
	b.WriteString(entry.Name)
	b.WriteString("\n")
	b.WriteString(entry.Description)
	b.WriteString("\n")
	b.WriteString(strings.Join(entry.Tags, " "))
	b.WriteString("\n")
	b.WriteString(entry.Base)
	return b.String()
}

// clusterDocument is the searchable text of one cluster: the conversation it was
// cut from (when the runner could attach it), the friction it names, and the
// verbatim evidence. Tags and tech_stack are what Stage 1 recognised when it
// recognised something, so they carry more signal per character than the summary.
func clusterDocument(cluster Cluster) string {
	var b strings.Builder
	for _, text := range cluster.Messages {
		b.WriteString(text)
		b.WriteString("\n")
	}
	b.WriteString(cluster.Summary)
	b.WriteString("\n")
	b.WriteString(cluster.FrictionCategory)
	b.WriteString("\n")
	b.WriteString(cluster.SkillHint)
	b.WriteString("\n")
	b.WriteString(strings.Join(cluster.Tags, " "))
	b.WriteString("\n")
	b.WriteString(strings.Join(cluster.TechStack, " "))
	b.WriteString("\n")
	for _, evidence := range cluster.Evidences {
		b.WriteString(evidence.VerbatimQuote)
		b.WriteString("\n")
	}
	return b.String()
}

// selectCandidates is Stage 1.5: for each cluster, rank the catalog by BM25 over
// that cluster's own text and return the top-k names. The result is keyed by
// cluster id so the runner can send each space only the skills its own clusters
// selected; a cluster whose text shares no term with any skill maps to nothing
// (absent, not an empty slice) and therefore collides against nothing.
func selectCandidates(clusters []Cluster, catalog []skill.Skill, topK int) map[string][]string {
	if topK <= 0 {
		topK = Defaults().TopK
	}
	// One document per distinct name: the catalog loader may carry the same skill
	// from two upstreams, and scoring it twice would let it occupy two top-k slots.
	names := make([]string, 0, len(catalog))
	docs := make([][]string, 0, len(catalog))
	byName := make(map[string]skill.Skill, len(catalog))
	for _, entry := range catalog {
		if entry.Name == "" {
			continue
		}
		if _, seen := byName[entry.Name]; seen {
			continue
		}
		byName[entry.Name] = entry
		names = append(names, entry.Name)
		docs = append(docs, bm25Terms(skillDocument(entry)))
	}
	index := newBM25Index(docs)

	selected := make(map[string][]string, len(clusters))
	for _, cluster := range clusters {
		if cluster.ClusterID == "" {
			continue
		}
		query := bm25Terms(clusterDocument(cluster))
		if len(query) == 0 {
			continue
		}
		type hit struct {
			name  string
			score float64
		}
		hits := make([]hit, 0, len(names))
		for i, name := range names {
			if score := index.score(i, query); score > 0 {
				hits = append(hits, hit{name: name, score: score})
			}
		}
		if len(hits) == 0 {
			continue
		}
		// Score first, name second: two equally plausible skills must not swap
		// places between runs, or the report and the payload would differ on a
		// rerun with identical input.
		sort.SliceStable(hits, func(i, j int) bool {
			if hits[i].score != hits[j].score {
				return hits[i].score > hits[j].score
			}
			return hits[i].name < hits[j].name
		})
		if len(hits) > topK {
			hits = hits[:topK]
		}
		picked := make([]string, len(hits))
		for i, entry := range hits {
			picked[i] = entry.name
		}
		selected[cluster.ClusterID] = picked
	}
	return selected
}
