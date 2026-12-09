package subgraph

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/llm"
	"github.com/johnwangggg/memory-collider/internal/mem"
	"github.com/johnwangggg/memory-collider/internal/redact"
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

// SemanticDiffOptions configures safety gates for LLM-assisted cross-lingual
// semantic alignment during `collider subgraph diff --semantic`.
type SemanticDiffOptions struct {
	PrivacySpaces   []string
	Remote          bool
	RedactionEngine *redact.Engine
}

const semanticDiffSystemPrompt = `You are Memory Collider's Cross-Lingual Subgraph Diff Analyst.

Compare each peer OKF skill against the user's local knowledge graph (communities and crystals) and canonical skills, including across Chinese and English.

Classify EVERY peer skill into exactly one category:
- "already_covered": the local graph or canonical skills already practice the same engineering principle (even if written in a different language such as Chinese vs English).
- "local_environment_conflict": the peer skill directly contradicts a local rule, tool policy, or environment constraint.
- "missing_high_value_procedure": a genuine complementary engineering procedure not yet covered locally.

Return ONLY a single JSON object (no prose outside JSON):
{
  "items": [
    {
      "peer_skill": "exact-peer-skill-name",
      "category": "already_covered | local_environment_conflict | missing_high_value_procedure",
      "matched_local": "name or title of matched local skill/crystal (if any)",
      "conflict_detail": "concrete conflict explanation (only for local_environment_conflict)",
      "rationale": "concise evidence-backed explanation"
    }
  ]
}`

// DiffWithStage runs static security scanning on the peer OKF bundle, enforces
// fail-closed privacy and L1/L2 redaction, and uses stage for cross-lingual
// (e.g. Chinese <-> English) semantic alignment. When stage is nil, it falls
// back to the deterministic zero-cost Diff.
func DiffWithStage(ctx context.Context, bundleDir string, snap mem.GraphSnapshot, localSkills []skill.Skill, stage llm.Stage, opts SemanticDiffOptions) (DiffReport, error) {
	baseReport, err := Diff(bundleDir, snap, localSkills)
	if err != nil || stage == nil || baseReport.PeerSkillsClean == 0 {
		return baseReport, err
	}

	// Fail-closed privacy gate before any LLM call (never discard allowed).
	safeSnap, allowed := mem.SendableGraphSnapshot(snap, opts.PrivacySpaces, opts.Remote)
	if !allowed {
		return DiffReport{}, fmt.Errorf("%w: space %q is configured as a privacy space and cannot be sent to a remote gateway", llm.ErrPrivacy, snap.SpaceID)
	}

	var redactStats redact.Stats
	if opts.RedactionEngine != nil {
		safeSnap = mem.RedactGraphSnapshot(opts.RedactionEngine, safeSnap, &redactStats)
	}

	// Reload clean peer skills (already scanned above, quarantine list preserved).
	peerSkills, _, err := upstream.LoadOKF(bundleDir, nil)
	if err != nil {
		return baseReport, nil
	}
	quarantinedSet := map[string]bool{}
	for _, q := range baseReport.Quarantined {
		quarantinedSet[q] = true
	}
	type peerEntry struct {
		Name string `json:"name"`
		Body string `json:"body"`
	}
	var cleanPeers []peerEntry
	cleanNames := map[string]bool{}
	for _, ps := range peerSkills {
		if quarantinedSet[ps.Name] {
			continue
		}
		cleanPeers = append(cleanPeers, peerEntry{Name: ps.Name, Body: ps.Content[upstream.SkillFileName]})
		cleanNames[ps.Name] = true
	}

	type localEntry struct {
		Name string `json:"name"`
		Body string `json:"body"`
	}
	var redactedLocals []localEntry
	for _, sk := range localSkills {
		body := sk.Body
		if opts.RedactionEngine != nil {
			masked, st := opts.RedactionEngine.Redact(body)
			body = masked
			redactStats.Add(st)
		}
		redactedLocals = append(redactedLocals, localEntry{Name: sk.Name, Body: body})
	}

	payloadBytes, err := json.Marshal(map[string]any{
		"peer_skills":  cleanPeers,
		"communities":  safeSnap.Communities,
		"crystals":     safeSnap.Crystals,
		"local_skills": redactedLocals,
	})
	if err != nil {
		return baseReport, nil
	}

	raw, err := stage.Call(ctx, semanticDiffSystemPrompt, string(payloadBytes), safeSnap.SpaceID)
	if err != nil {
		return DiffReport{}, err
	}
	cleaned := strings.TrimSpace(string(raw))
	if strings.HasPrefix(cleaned, "```") {
		if idx := strings.IndexByte(cleaned, '\n'); idx >= 0 {
			cleaned = cleaned[idx+1:]
		}
		cleaned = strings.TrimSuffix(strings.TrimSpace(cleaned), "```")
		cleaned = strings.TrimSpace(cleaned)
	}
	var parsed struct {
		Items []DiffItem `json:"items"`
	}
	if err := json.Unmarshal([]byte(cleaned), &parsed); err != nil {
		return baseReport, nil
	}

	// Build deterministic fallback index for any peer skill omitted by the model.
	fallbackByPeer := map[string]DiffItem{}
	for _, it := range baseReport.MissingProcedures {
		fallbackByPeer[it.PeerSkill] = it
	}
	for _, it := range baseReport.AlreadyCovered {
		fallbackByPeer[it.PeerSkill] = it
	}
	for _, it := range baseReport.LocalConflicts {
		fallbackByPeer[it.PeerSkill] = it
	}

	out := DiffReport{
		BundleDir:         baseReport.BundleDir,
		PeerSkillsScanned: baseReport.PeerSkillsScanned,
		PeerSkillsClean:   baseReport.PeerSkillsClean,
		Quarantined:       baseReport.Quarantined,
		SecurityAlerts:    baseReport.SecurityAlerts,
		MissingProcedures: []DiffItem{},
		AlreadyCovered:    []DiffItem{},
		LocalConflicts:    []DiffItem{},
	}
	classified := map[string]bool{}
	appendItem := func(it DiffItem) {
		switch it.Category {
		case DiffAlreadyCovered:
			out.AlreadyCovered = append(out.AlreadyCovered, it)
		case DiffLocalConflict:
			out.LocalConflicts = append(out.LocalConflicts, it)
		default:
			it.Category = DiffMissingProcedure
			out.MissingProcedures = append(out.MissingProcedures, it)
		}
	}
	for _, it := range parsed.Items {
		if !cleanNames[it.PeerSkill] || classified[it.PeerSkill] {
			continue
		}
		classified[it.PeerSkill] = true
		appendItem(it)
	}
	for name := range cleanNames {
		if !classified[name] {
			if fb, ok := fallbackByPeer[name]; ok {
				appendItem(fb)
			}
		}
	}
	return out, nil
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
