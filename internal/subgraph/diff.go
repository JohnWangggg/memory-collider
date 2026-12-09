package subgraph

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/mem"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/upstream"
)

// Structural diff classifications for peer OKF bundles vs local context.
const (
	DiffMissingProcedure = "missing_high_value_procedure"
	DiffAlreadyCovered   = "already_covered"
	DiffLocalConflict    = "local_environment_conflict"
)

// ErrAllPeerSkillsQuarantined is returned when static security scanning blocks
// every procedural note in a peer OKF bundle.
var ErrAllPeerSkillsQuarantined = errors.New("security scan quarantined every skill in peer OKF bundle")

// DiffItem is one classified peer OKF procedure compared against local context.
type DiffItem struct {
	PeerSkill      string  `json:"peer_skill"`
	Category       string  `json:"category"`
	MatchedLocal   string  `json:"matched_local,omitempty"`
	OverlapScore   float64 `json:"overlap_score"`
	ConflictDetail string  `json:"conflict_detail,omitempty"`
	Rationale      string  `json:"rationale"`
}

// DiffReport is the structured result of `collider subgraph diff`.
type DiffReport struct {
	BundleDir         string           `json:"bundle_dir"`
	PeerSkillsScanned int              `json:"peer_skills_scanned"`
	PeerSkillsClean   int              `json:"peer_skills_clean"`
	Quarantined       []string         `json:"quarantined,omitempty"`
	SecurityAlerts    []upstream.Alert `json:"security_alerts,omitempty"`
	MissingProcedures []DiffItem       `json:"missing_procedures"`
	AlreadyCovered    []DiffItem       `json:"already_covered"`
	LocalConflicts    []DiffItem       `json:"local_conflicts"`
}

type localCorpusItem struct {
	name   string
	body   string
	tokens map[string]bool
	neg    bool
	pos    bool
}

// Diff scans an external/peer OKF bundle through internal/upstream/scan.go and
// structurally compares its clean procedural notes against a local GraphSnapshot
// and canonical skills.
func Diff(bundleDir string, snap mem.GraphSnapshot, localSkills []skill.Skill) (DiffReport, error) {
	peerSkills, _, err := upstream.LoadOKF(bundleDir, nil)
	if err != nil {
		return DiffReport{}, fmt.Errorf("load peer OKF bundle %s: %w", bundleDir, err)
	}

	fetched := upstream.Fetched{
		Name:   "peer-okf",
		Type:   "okf",
		Root:   bundleDir,
		Skills: peerSkills,
	}
	alerts, err := upstream.ScanSkills(fetched, config.UpstreamGuard{})
	if err != nil {
		return DiffReport{}, fmt.Errorf("scan peer OKF bundle: %w", err)
	}
	bad := upstream.QuarantinedSkills(alerts)

	var clean []upstream.Skill
	var quarantined []string
	for _, ps := range peerSkills {
		if bad[ps.Name] {
			quarantined = append(quarantined, ps.Name)
			continue
		}
		clean = append(clean, ps)
	}
	sort.Strings(quarantined)

	report := DiffReport{
		BundleDir:         bundleDir,
		PeerSkillsScanned: len(peerSkills),
		PeerSkillsClean:   len(clean),
		Quarantined:       quarantined,
		SecurityAlerts:    alerts,
		MissingProcedures: []DiffItem{},
		AlreadyCovered:    []DiffItem{},
		LocalConflicts:    []DiffItem{},
	}
	if len(peerSkills) > 0 && len(clean) == 0 {
		return report, ErrAllPeerSkillsQuarantined
	}

	corpus := buildLocalCorpus(snap, localSkills)

	for _, ps := range clean {
		body := ps.Content[upstream.SkillFileName]
		peerTokens := tokenize(ps.Name + " " + body)
		peerNeg := hasProhibition(body)
		peerPos := hasMandate(body)

		bestScore := 0.0
		bestLocal := localCorpusItem{}
		for _, loc := range corpus {
			score := overlapRatio(peerTokens, loc.tokens)
			if strings.EqualFold(ps.Name, loc.name) && score < 0.85 {
				score = 0.85
			}
			if score > bestScore {
				bestScore = score
				bestLocal = loc
			}
		}

		// Distinguish: (c) local environment conflict, (b) already covered, (a) missing high-value procedure.
		if bestScore >= 0.25 && ((peerPos && bestLocal.neg && !peerNeg) || (peerNeg && bestLocal.pos && !peerPos)) {
			report.LocalConflicts = append(report.LocalConflicts, DiffItem{
				PeerSkill:      ps.Name,
				Category:       DiffLocalConflict,
				MatchedLocal:   bestLocal.name,
				OverlapScore:   round2(bestScore),
				ConflictDetail: fmt.Sprintf("peer directive conflicts with local rule/practice in %q", bestLocal.name),
				Rationale:      fmt.Sprintf("opposing directive polarity against local %q (overlap %.2f)", bestLocal.name, bestScore),
			})
			continue
		}

		if bestScore >= 0.35 {
			report.AlreadyCovered = append(report.AlreadyCovered, DiffItem{
				PeerSkill:    ps.Name,
				Category:     DiffAlreadyCovered,
				MatchedLocal: bestLocal.name,
				OverlapScore: round2(bestScore),
				Rationale:    fmt.Sprintf("already covered by local %q (overlap %.2f)", bestLocal.name, bestScore),
			})
			continue
		}

		report.MissingProcedures = append(report.MissingProcedures, DiffItem{
			PeerSkill:    ps.Name,
			Category:     DiffMissingProcedure,
			MatchedLocal: bestLocal.name,
			OverlapScore: round2(bestScore),
			Rationale:    "complementary peer procedure not yet covered in local graph or canonical skills",
		})
	}

	return report, nil
}

// FormatDiffMarkdown renders a human-readable Markdown summary of a subgraph diff.
func FormatDiffMarkdown(r DiffReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Subgraph OKF Diff (`%s`)\n\n", r.BundleDir)
	fmt.Fprintf(&b, "- Peer skills: %d scanned, %d clean", r.PeerSkillsScanned, r.PeerSkillsClean)
	if len(r.Quarantined) > 0 {
		fmt.Fprintf(&b, ", %d quarantined (%s)", len(r.Quarantined), strings.Join(r.Quarantined, ", "))
	}
	b.WriteString("\n\n")

	b.WriteString("## Missing High-Value Peer Procedures\n\n")
	if len(r.MissingProcedures) == 0 {
		b.WriteString("_None._\n\n")
	} else {
		for _, item := range r.MissingProcedures {
			fmt.Fprintf(&b, "- **`%s`**: %s\n", item.PeerSkill, item.Rationale)
		}
		b.WriteString("\n")
	}

	b.WriteString("## Already Covered Locally\n\n")
	if len(r.AlreadyCovered) == 0 {
		b.WriteString("_None._\n\n")
	} else {
		for _, item := range r.AlreadyCovered {
			fmt.Fprintf(&b, "- **`%s`** (~ `%s`, overlap %.2f): %s\n", item.PeerSkill, item.MatchedLocal, item.OverlapScore, item.Rationale)
		}
		b.WriteString("\n")
	}

	b.WriteString("## Local Environment Conflicts\n\n")
	if len(r.LocalConflicts) == 0 {
		b.WriteString("_None._\n\n")
	} else {
		for _, item := range r.LocalConflicts {
			fmt.Fprintf(&b, "- **`%s`** vs `%s`: %s\n", item.PeerSkill, item.MatchedLocal, item.ConflictDetail)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func buildLocalCorpus(snap mem.GraphSnapshot, localSkills []skill.Skill) []localCorpusItem {
	var out []localCorpusItem
	for _, sk := range localSkills {
		text := sk.Name + " " + sk.Description + " " + sk.Body
		out = append(out, localCorpusItem{
			name:   sk.Name,
			body:   text,
			tokens: tokenize(text),
			neg:    hasProhibition(text),
			pos:    hasMandate(text),
		})
	}
	for _, c := range snap.Crystals {
		text := c.Title + " " + c.Body
		out = append(out, localCorpusItem{
			name:   c.Title,
			body:   text,
			tokens: tokenize(text),
			neg:    hasProhibition(text),
			pos:    hasMandate(text),
		})
	}
	for _, comm := range snap.Communities {
		text := comm.Name + " " + comm.Summary
		out = append(out, localCorpusItem{
			name:   comm.Name,
			body:   text,
			tokens: tokenize(text),
			neg:    hasProhibition(text),
			pos:    hasMandate(text),
		})
	}
	return out
}

var stopWords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "that": true,
	"this": true, "from": true, "into": true, "your": true, "when": true,
	"must": true, "always": true, "never": true, "avoid": true, "before": true,
	"after": true, "should": true, "using": true, "have": true, "will": true,
	"name": true, "title": true, "type": true, "status": true, "active": true,
	"description": true, "procedure": true, "guardrail": true, "provenance": true,
	"trust": true, "curated": true, "high": true,
}

func tokenize(s string) map[string]bool {
	out := map[string]bool{}
	words := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for _, w := range words {
		if len(w) < 3 || stopWords[w] {
			continue
		}
		out[w] = true
	}
	return out
}

func overlapRatio(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if b[k] {
			inter++
		}
	}
	denom := len(a)
	if len(b) < denom {
		denom = len(b)
	}
	if denom == 0 {
		return 0
	}
	return float64(inter) / float64(denom)
}

func hasProhibition(s string) bool {
	l := strings.ToLower(s)
	for _, kw := range []string{"never ", "do not ", "don't ", "forbid", "must not", "prohibit", "avoid "} {
		if strings.Contains(l, kw) {
			return true
		}
	}
	return false
}

func hasMandate(s string) bool {
	l := strings.ToLower(s)
	for _, kw := range []string{"always ", "must ", "require ", "enforce ", "use "} {
		if strings.Contains(l, kw) {
			return true
		}
	}
	return false
}

func round2(v float64) float64 {
	return float64(int(v*100+0.5)) / 100
}
