package retro

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"

	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/llm"
	"github.com/johnwangggg/memory-collider/internal/mem"
	"github.com/johnwangggg/memory-collider/internal/patch"
)

// TrackedSkill represents a locally adopted skill whose upstream has published
// a newer revision (`Base` != `UpstreamBody`) while `Local` may hold custom
// overrides and preserve zones.
type TrackedSkill struct {
	Name         string `json:"name"`
	Scope        string `json:"scope"`
	Upstream     string `json:"upstream,omitempty"`
	LocalPath    string `json:"local_path,omitempty"`
	Base         string `json:"-"`
	UpstreamBody string `json:"-"`
	Local        string `json:"-"`
}

type sectionBullet struct {
	section string
	line    string
	norm    string
}

const evolveSemanticPrompt = `You are Memory Collider's Cross-Lingual Practice Matcher.

Given a list of candidate upstream engineering rules and the user's local knowledge graph (communities, crystals) and recent sessions (which may be in Chinese, English, or mixed), determine which candidate rules are ALREADY consistently practiced locally.

Return ONLY a single JSON object (no prose outside JSON):
{
  "already_practiced_ids": ["r1"]
}`

// ComputeThreeWayUpgrades runs deterministic lexical matching (zero-cost).
func ComputeThreeWayUpgrades(tracked []TrackedSkill, snap mem.GraphSnapshot, sessions []SessionSummary) []collide.Accepted {
	return ComputeThreeWayUpgradesWithStage(context.Background(), tracked, snap, sessions, nil)
}

// ComputeThreeWayUpgradesWithStage closes the Git-style cognitive merge loop:
//
//	(Base + Upstream diff) × (Local Override + Preserve Zones) × (Graph Crystals + Real Sessions)
//
// When stage is non-nil, candidate upstream rules that pass fast lexical checks
// are also checked semantically against the (already redacted) local graph and
// sessions so Chinese <-> English equivalence suppresses spurious churn.
func ComputeThreeWayUpgradesWithStage(ctx context.Context, tracked []TrackedSkill, snap mem.GraphSnapshot, sessions []SessionSummary, stage llm.Stage) []collide.Accepted {
	if len(tracked) == 0 {
		return nil
	}
	practiceDocs := buildPracticeDocs(snap, sessions)

	// Collect candidate upstream deltas per skill after fast lexical filtering.
	type pendingDelta struct {
		id     string
		bullet sectionBullet
	}
	skillDeltas := make([][]pendingDelta, len(tracked))
	var allCandidates []map[string]string
	seq := 0
	for i, sk := range tracked {
		if strings.TrimSpace(sk.Base) == "" || strings.TrimSpace(sk.UpstreamBody) == "" || strings.TrimSpace(sk.Local) == "" {
			continue
		}
		if sk.Base == sk.UpstreamBody {
			continue
		}
		baseSet := bulletSet(extractSectionBullets(sk.Base))
		localSet := bulletSet(extractSectionBullets(sk.Local))
		for _, ub := range extractSectionBullets(sk.UpstreamBody) {
			if baseSet[ub.norm] || localSet[ub.norm] {
				continue
			}
			if alreadyPracticedLocally(ub.line, practiceDocs) {
				continue
			}
			seq++
			id := fmt.Sprintf("r%d", seq)
			skillDeltas[i] = append(skillDeltas[i], pendingDelta{id: id, bullet: ub})
			allCandidates = append(allCandidates, map[string]string{
				"id":    id,
				"skill": sk.Name,
				"rule":  ub.line,
			})
		}
	}

	semanticallyPracticed := map[string]bool{}
	if stage != nil && len(allCandidates) > 0 && (len(snap.Communities) > 0 || len(snap.Crystals) > 0 || len(sessions) > 0) {
		semanticallyPracticed = matchPracticedSemantically(ctx, stage, snap, sessions, allCandidates)
	}

	var proposals []collide.Accepted
	for i, sk := range tracked {
		deltas := skillDeltas[i]
		if len(deltas) == 0 {
			continue
		}
		localSections := sectionNames(sk.Local)
		var ops []patch.Op
		var adoptedRules []string
		for _, d := range deltas {
			if semanticallyPracticed[d.id] {
				continue
			}
			ub := d.bullet
			if ub.section != "" && localSections[strings.ToLower(ub.section)] {
				ops = append(ops, patch.Op{
					Op:             "append_to_section",
					SectionHeading: ub.section,
					Content:        ub.line,
				})
			} else if len(localSections) > 0 {
				anchor := firstSafeHeading(sk.Local)
				heading := ub.section
				if heading == "" {
					heading = "Upstream Guardrails"
				}
				if anchor != "" {
					ops = append(ops, patch.Op{
						Op:           "insert_section_after",
						AfterHeading: anchor,
						Heading:      heading,
						Content:      ub.line,
					})
					localSections[strings.ToLower(heading)] = true
				}
			}
			adoptedRules = append(adoptedRules, strings.TrimSpace(strings.TrimPrefix(ub.line, "- ")))
		}
		if len(ops) == 0 {
			continue
		}

		// Verify patch mechanically against Local (enforces preserve-zone integrity!).
		// If the target section holds a preserve block, patch.Apply refuses
		// append_to_section; fall back to insert_section_after so the preserve
		// block stays completely untouched.
		applied, err := patch.Apply(sk.Local, ops)
		if err != nil {
			anchor := firstSafeHeading(sk.Local)
			if anchor == "" {
				continue
			}
			var lines []string
			for _, op := range ops {
				if strings.TrimSpace(op.Content) != "" {
					lines = append(lines, strings.TrimSpace(op.Content))
				}
			}
			fallbackOps := []patch.Op{{
				Op:           "insert_section_after",
				AfterHeading: anchor,
				Heading:      "Upstream Upgrades",
				Content:      strings.Join(lines, "\n"),
			}}
			applied, err = patch.Apply(sk.Local, fallbackOps)
			if err != nil {
				continue
			}
			ops = fallbackOps
		}
		if applied.Content == sk.Local {
			continue
		}

		scope := sk.Scope
		if scope == "" {
			scope = "global"
		}
		proposals = append(proposals, collide.Accepted{
			Candidate: collide.Candidate{
				SkillName:     sk.Name,
				CollisionType: "upstream_upgrade",
				TargetScope:   scope,
				Confidence:    0.9,
				Rationale: fmt.Sprintf("Upstream %q added %d check(s) not yet practiced in local graph/sessions: %s",
					sk.Upstream, len(adoptedRules), strings.Join(adoptedRules, "; ")),
				PatchOps: ops,
			},
			Path:         sk.LocalPath,
			BaseHash:     patch.Hash(sk.Local),
			UpstreamHash: patch.Hash(sk.UpstreamBody),
			Patched:      applied.Content,
			Diff:         patch.Diff(sk.Local, applied.Content),
			Severity:     "medium",
		})
	}
	return proposals
}

func matchPracticedSemantically(ctx context.Context, stage llm.Stage, snap mem.GraphSnapshot, sessions []SessionSummary, candidates []map[string]string) map[string]bool {
	payload, err := json.Marshal(map[string]any{
		"candidates":  candidates,
		"communities": snap.Communities,
		"crystals":    snap.Crystals,
		"sessions":    sessions,
	})
	if err != nil {
		return nil
	}
	raw, err := stage.Call(ctx, evolveSemanticPrompt, string(payload), snap.SpaceID)
	if err != nil {
		return nil
	}
	cleaned := strings.TrimSpace(string(raw))
	if strings.HasPrefix(cleaned, "```") {
		if idx := strings.IndexByte(cleaned, '\n'); idx >= 0 {
			cleaned = cleaned[idx+1:]
		}
		cleaned = strings.TrimSuffix(strings.TrimSpace(cleaned), "```")
		cleaned = strings.TrimSpace(cleaned)
	}
	var resp struct {
		AlreadyPracticedIDs []string `json:"already_practiced_ids"`
	}
	if err := json.Unmarshal([]byte(cleaned), &resp); err != nil {
		return nil
	}
	out := make(map[string]bool, len(resp.AlreadyPracticedIDs))
	for _, id := range resp.AlreadyPracticedIDs {
		out[strings.TrimSpace(id)] = true
	}
	return out
}

func markdownHeading(trimmed string) (int, string, bool) {
	if !strings.HasPrefix(trimmed, "#") {
		return 0, "", false
	}
	level := 0
	for level < len(trimmed) && trimmed[level] == '#' {
		level++
	}
	if level == 0 || level > 6 || level >= len(trimmed) || trimmed[level] != ' ' {
		return 0, "", false
	}
	return level, strings.TrimSpace(trimmed[level+1:]), true
}

func extractSectionBullets(md string) []sectionBullet {
	// Strip YAML frontmatter if present.
	body := md
	if strings.HasPrefix(body, "---") {
		if idx := strings.Index(body[3:], "\n---"); idx >= 0 {
			body = body[3+idx+4:]
		}
	}
	var out []sectionBullet
	currentSection := ""
	inPreserve := false
	inOverrideDepth := 0
	for _, rawLine := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if strings.Contains(trimmed, patch.PreserveStart) {
			inPreserve = true
			continue
		}
		if strings.Contains(trimmed, patch.PreserveEnd) {
			inPreserve = false
			continue
		}
		if inPreserve {
			continue
		}
		if level, heading, ok := markdownHeading(trimmed); ok {
			if inOverrideDepth > 0 && level <= inOverrideDepth {
				inOverrideDepth = 0
			}
			if inOverrideDepth == 0 && patch.IsOverrideHeading(trimmed) {
				inOverrideDepth = level
				currentSection = ""
				continue
			}
			if inOverrideDepth > 0 {
				continue
			}
			currentSection = heading
			continue
		}
		if inOverrideDepth > 0 {
			continue
		}
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
			norm := normalizeRule(trimmed)
			if len(norm) >= 8 {
				out = append(out, sectionBullet{
					section: currentSection,
					line:    "- " + strings.TrimSpace(trimmed[2:]),
					norm:    norm,
				})
			}
		}
	}
	return out
}

func bulletSet(items []sectionBullet) map[string]bool {
	set := make(map[string]bool, len(items))
	for _, it := range items {
		set[it.norm] = true
	}
	return set
}

func sectionNames(md string) map[string]bool {
	out := map[string]bool{}
	inOverrideDepth := 0
	for _, line := range strings.Split(md, "\n") {
		trimmed := strings.TrimSpace(line)
		level, h, ok := markdownHeading(trimmed)
		if !ok {
			continue
		}
		if inOverrideDepth > 0 && level <= inOverrideDepth {
			inOverrideDepth = 0
		}
		if inOverrideDepth == 0 && patch.IsOverrideHeading(trimmed) {
			inOverrideDepth = level
			continue
		}
		if inOverrideDepth > 0 || h == "" {
			continue
		}
		out[strings.ToLower(h)] = true
	}
	return out
}

func firstSafeHeading(md string) string {
	inOverrideDepth := 0
	for _, line := range strings.Split(md, "\n") {
		trimmed := strings.TrimSpace(line)
		level, h, ok := markdownHeading(trimmed)
		if !ok {
			continue
		}
		if inOverrideDepth > 0 && level <= inOverrideDepth {
			inOverrideDepth = 0
		}
		if inOverrideDepth == 0 && patch.IsOverrideHeading(trimmed) {
			inOverrideDepth = level
			continue
		}
		if inOverrideDepth > 0 {
			continue
		}
		if level == 2 && h != "" {
			return h
		}
	}
	for _, line := range strings.Split(md, "\n") {
		trimmed := strings.TrimSpace(line)
		if level, h, ok := markdownHeading(trimmed); ok && level == 1 && h != "" {
			return h
		}
	}
	return ""
}

func buildPracticeDocs(snap mem.GraphSnapshot, sessions []SessionSummary) []map[string]bool {
	var docs []map[string]bool
	for _, c := range snap.Communities {
		if toks := ruleTokens(c.Name + " " + c.Summary); len(toks) > 0 {
			docs = append(docs, toks)
		}
	}
	for _, c := range snap.Crystals {
		if toks := ruleTokens(c.Title + " " + c.Body); len(toks) > 0 {
			docs = append(docs, toks)
		}
	}
	for _, s := range sessions {
		if toks := ruleTokens(s.Summary + " " + s.Excerpt); len(toks) > 0 {
			docs = append(docs, toks)
		}
	}
	return docs
}

func alreadyPracticedLocally(ruleLine string, practiceDocs []map[string]bool) bool {
	rt := ruleTokens(ruleLine)
	if len(rt) == 0 {
		return false
	}
	for _, doc := range practiceDocs {
		hits := 0
		for tok := range rt {
			if doc[tok] {
				hits++
			}
		}
		if float64(hits)/float64(len(rt)) >= 0.55 {
			return true
		}
	}
	return false
}

var evolveStopWords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "that": true,
	"this": true, "from": true, "into": true, "your": true, "when": true,
	"must": true, "always": true, "never": true, "before": true, "after": true,
	"should": true, "using": true, "every": true, "make": true, "sure": true,
}

func ruleTokens(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len(w) >= 3 && !evolveStopWords[w] {
			out[w] = true
		}
	}
	return out
}

func normalizeRule(line string) string {
	cleaned := strings.TrimSpace(strings.TrimLeft(line, "-* "))
	return strings.ToLower(strings.Join(strings.Fields(cleaned), " "))
}
