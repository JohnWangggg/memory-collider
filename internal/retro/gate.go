package retro

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/mem"
)

// Valid triage buckets for Upstream Pack Onboarding Triage.
const (
	BucketAlreadyInternalized = "already_internalized"
	BucketHighValueGapPilot   = "high_value_gap_pilot"
	BucketHeavyNeedsAdapt     = "heavy_needs_adaptation"
	BucketNotApplicable       = "not_applicable"
)

type retroGroundIndex struct {
	communities       map[string][]string // id -> individual verbatim fields (whitespace normalized only)
	crystals          map[string][]string // id -> individual verbatim fields (whitespace normalized only)
	crystalSources    map[string][]string // crystal id -> source ids (e.g. thread ids)
	threads           map[string][]string // id -> individual verbatim fields (whitespace normalized only)
	threadContentHash map[string]string   // id -> sha256 of normalized content (dedupes duplicated imports)
	benchmarks        map[string]string   // lower(name) -> case-folded whitespace-normalized body
	manualSkill       map[string]bool     // lower(skillName) -> disable-model-invocation
}

func newGroundIndex(snap mem.GraphSnapshot, sessions []SessionSummary, benchmarks []Benchmark, canonical []CanonicalSkill) retroGroundIndex {
	idx := retroGroundIndex{
		communities:       make(map[string][]string, len(snap.Communities)),
		crystals:          make(map[string][]string, len(snap.Crystals)),
		crystalSources:    make(map[string][]string, len(snap.Crystals)),
		threads:           make(map[string][]string, len(sessions)),
		threadContentHash: make(map[string]string, len(sessions)),
		benchmarks:        make(map[string]string, len(benchmarks)),
		manualSkill:       make(map[string]bool),
	}
	for _, c := range snap.Communities {
		if id := strings.TrimSpace(c.ID); id != "" {
			idx.communities[id] = nonEmptyVerbatimFields(c.Name, c.Summary)
		}
	}
	for _, c := range snap.Crystals {
		if id := strings.TrimSpace(c.ID); id != "" {
			idx.crystals[id] = nonEmptyVerbatimFields(c.Title, c.Body)
			for _, src := range c.Sources {
				if sid := strings.TrimSpace(src.ID); sid != "" {
					idx.crystalSources[id] = append(idx.crystalSources[id], sid)
				}
			}
		}
	}
	for _, s := range sessions {
		if id := strings.TrimSpace(s.ThreadID); id != "" {
			rawFields := make([]string, 0, 2+len(s.ReworkSpans))
			rawFields = append(rawFields, s.Summary, s.Excerpt)
			rawFields = append(rawFields, s.ReworkSpans...)
			fields := nonEmptyVerbatimFields(rawFields...)
			idx.threads[id] = fields
			if len(fields) > 0 {
				sum := sha256.Sum256([]byte(strings.Join(fields, "\x00")))
				idx.threadContentHash[id] = hex.EncodeToString(sum[:8])
			}
		}
	}
	for _, b := range benchmarks {
		key := strings.ToLower(strings.TrimSpace(b.Name))
		if key != "" {
			idx.benchmarks[key] = normalizeText(b.Body)
		}
	}
	for _, sk := range canonical {
		if sk.DisableModelInvocation {
			idx.manualSkill[strings.ToLower(strings.TrimSpace(sk.Name))] = true
		}
	}
	return idx
}

func nonEmptyVerbatimFields(items ...string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if norm := normalizeWhitespace(item); norm != "" {
			out = append(out, norm)
		}
	}
	return out
}

func containsInAnyField(fields []string, normQuote string) bool {
	for _, f := range fields {
		if strings.Contains(f, normQuote) {
			return true
		}
	}
	return false
}

// ApplyAntiFluffGate verifies every Mode B finding against real local evidence
// and verbatim/anchored external benchmark clauses. Generic textbook advice
// without concrete local behavioral contrast or grounded citations is dropped.
func ApplyAntiFluffGate(raw llmRetroResponse, snap mem.GraphSnapshot, sessions []SessionSummary, benchmarks []Benchmark, canonical []CanonicalSkill) (gated llmRetroResponse, dropped []DroppedFinding) {
	idx := newGroundIndex(snap, sessions, benchmarks, canonical)

	// 1. Structural Workflow Gaps: require >= 2 distinct grounded local citations,
	// a grounded external benchmark anchor, and concrete behavioral contrast.
	for _, gap := range raw.StructuralGaps {
		gap.Title = strings.TrimSpace(gap.Title)
		gap.LocalHabit = strings.TrimSpace(gap.LocalHabit)
		gap.BenchmarkName = strings.TrimSpace(gap.BenchmarkName)
		gap.BenchmarkAnchor = strings.TrimSpace(gap.BenchmarkAnchor)
		gap.Contrast = strings.TrimSpace(gap.Contrast)

		if gap.LocalHabit == "" || gap.Contrast == "" {
			dropped = append(dropped, DroppedFinding{
				Section: "structural_gaps",
				Title:   gap.Title,
				Reason:  "generic_without_contrast",
				Detail:  "finding lacks concrete local habit or behavioral contrast",
			})
			continue
		}

		validCitations, distinctKeys := filterGroundedCitations(gap.LocalCitations, idx)
		if len(distinctKeys) < 2 {
			dropped = append(dropped, DroppedFinding{
				Section: "structural_gaps",
				Title:   gap.Title,
				Reason:  "insufficient_local_citations",
				Detail:  fmt.Sprintf("requires >= 2 distinct grounded local evidence pointers, found %d", len(distinctKeys)),
			})
			continue
		}

		if !anchorMatchesBenchmark(gap.BenchmarkName, gap.BenchmarkAnchor, idx.benchmarks) {
			dropped = append(dropped, DroppedFinding{
				Section: "structural_gaps",
				Title:   gap.Title,
				Reason:  "ungrounded_benchmark_anchor",
				Detail:  fmt.Sprintf("benchmark anchor %q was not found in benchmark %q", gap.BenchmarkAnchor, gap.BenchmarkName),
			})
			continue
		}

		gap.LocalCitations = validCitations
		gated.StructuralGaps = append(gated.StructuralGaps, gap)
	}

	// 2. Mature Cross-Project Principles: require >= 2 grounded local citations.
	for _, p := range raw.MaturePrinciples {
		p.Title = strings.TrimSpace(p.Title)
		p.SteeringTerm = strings.TrimSpace(p.SteeringTerm)
		p.Summary = strings.TrimSpace(p.Summary)
		validCitations, distinctKeys := filterGroundedCitations(p.LocalCitations, idx)
		if p.Title == "" || len(distinctKeys) < 2 {
			dropped = append(dropped, DroppedFinding{
				Section: "mature_principles",
				Title:   p.Title,
				Reason:  "insufficient_local_citations",
				Detail:  fmt.Sprintf("mature principle requires >= 2 grounded local citations, found %d", len(distinctKeys)),
			})
			continue
		}
		p.LocalCitations = validCitations
		gated.MaturePrinciples = append(gated.MaturePrinciples, p)
	}

	// 3. Structural Escalation Candidates: require concrete target + proposal.
	for _, esc := range raw.StructuralEscalations {
		esc.RuleText = strings.TrimSpace(esc.RuleText)
		esc.Proposal = strings.TrimSpace(esc.Proposal)
		esc.EscalationTarget = normalizeEscalationTarget(esc.EscalationTarget)
		if esc.RuleText == "" || esc.Proposal == "" || esc.EscalationTarget == "" {
			dropped = append(dropped, DroppedFinding{
				Section: "structural_escalations",
				Title:   esc.SkillName,
				Reason:  "incomplete_escalation",
				Detail:  "escalation candidate must specify rule_text, escalation_target (test|lint|type|script), and proposal",
			})
			continue
		}
		gated.StructuralEscalations = append(gated.StructuralEscalations, esc)
	}

	// 4. Stale / Mis-scoped Rules: never flag disable-model-invocation skills as unobserved auto rules.
	for _, stale := range raw.StaleRules {
		stale.SkillName = strings.TrimSpace(stale.SkillName)
		stale.Reason = strings.ToLower(strings.TrimSpace(stale.Reason))
		if stale.Reason == "unobserved_auto_rule" && idx.manualSkill[strings.ToLower(stale.SkillName)] {
			dropped = append(dropped, DroppedFinding{
				Section: "stale_rules",
				Title:   stale.SkillName,
				Reason:  "manual_invocation_protected",
				Detail:  "skill declares disable-model-invocation: true and must not be pruned as unobserved",
			})
			continue
		}
		if stale.SkillName == "" || stale.Reason == "" {
			continue
		}
		gated.StaleRules = append(gated.StaleRules, stale)
	}

	// 5. Optional Follow-Up Actions.
	for _, act := range raw.FollowUpActions {
		act.Kind = strings.TrimSpace(act.Kind)
		act.Target = strings.TrimSpace(act.Target)
		act.Rationale = strings.TrimSpace(act.Rationale)
		if act.Kind == "" || act.Target == "" {
			continue
		}
		gated.FollowUpActions = append(gated.FollowUpActions, act)
	}

	// 6. Upstream Pack Onboarding Triage.
	for _, entry := range raw.Triage {
		entry.BenchmarkName = strings.TrimSpace(entry.BenchmarkName)
		entry.Bucket = normalizeTriageBucket(entry.Bucket)
		entry.Rationale = strings.TrimSpace(entry.Rationale)
		if entry.BenchmarkName == "" || entry.Bucket == "" {
			continue
		}
		if len(idx.benchmarks) > 0 {
			if _, ok := idx.benchmarks[strings.ToLower(entry.BenchmarkName)]; !ok {
				dropped = append(dropped, DroppedFinding{
					Section: "triage",
					Title:   entry.BenchmarkName,
					Reason:  "unknown_benchmark",
					Detail:  fmt.Sprintf("triage entry references unknown benchmark %q", entry.BenchmarkName),
				})
				continue
			}
		}
		validCitations, _ := filterGroundedCitations(entry.LocalCitations, idx)
		entry.LocalCitations = validCitations
		gated.Triage = append(gated.Triage, entry)
	}

	return gated, dropped
}

func filterGroundedCitations(items []EvidencePointer, idx retroGroundIndex) ([]EvidencePointer, []string) {
	return filterGroundedCitationsStrict(items, idx, false)
}

// filterGroundedCitationsStrict verifies each citation against the ground index:
//  1. The referenced ID must exist in the supplied local evidence.
//  2. If requireQuote is true, a non-empty verbatim quote (>=6 normalized chars)
//     must appear in that source's normalized text. Even when requireQuote is
//     false, any supplied quote of >=6 normalized chars is still checked
//     verbatim so confabulated quotes cannot pass.
//  3. Independent-event deduplication: a thread and a Crystal derived from that
//     same thread (or two Crystals sharing the same underlying source ID) count
//     as ONE independent event, never two.
func filterGroundedCitationsStrict(items []EvidencePointer, idx retroGroundIndex, requireQuote bool) ([]EvidencePointer, []string) {
	seen := map[string]bool{}
	seenEvents := map[string]bool{}
	var valid []EvidencePointer
	var keys []string
	for _, ptr := range items {
		ptr.Kind = strings.ToLower(strings.TrimSpace(ptr.Kind))
		ptr.ID = strings.TrimSpace(ptr.ID)
		ptr.Quote = strings.TrimSpace(ptr.Quote)
		if ptr.ID == "" {
			continue
		}
		var (
			sourceFields []string
			grounded     bool
		)
		switch ptr.Kind {
		case "community":
			sourceFields, grounded = idx.communities[ptr.ID]
		case "crystal":
			sourceFields, grounded = idx.crystals[ptr.ID]
		case "thread", "session":
			ptr.Kind = "thread"
			sourceFields, grounded = idx.threads[ptr.ID]
		default:
			// Infer kind if model omitted it but ID is grounded.
			switch {
			case hasFieldKey(idx.communities, ptr.ID):
				ptr.Kind = "community"
				sourceFields, grounded = idx.communities[ptr.ID]
			case hasFieldKey(idx.crystals, ptr.ID):
				ptr.Kind = "crystal"
				sourceFields, grounded = idx.crystals[ptr.ID]
			case hasFieldKey(idx.threads, ptr.ID):
				ptr.Kind = "thread"
				sourceFields, grounded = idx.threads[ptr.ID]
			}
		}
		if !grounded {
			continue
		}

		// Verbatim quote check within a single source field (prevents cross-field splicing).
		// Only whitespace is normalized: case or wording changes are not quotes.
		normQuote := normalizeWhitespace(ptr.Quote)
		if requireQuote {
			if len(normQuote) < 6 || !containsInAnyField(sourceFields, normQuote) {
				continue
			}
		} else if len(normQuote) >= 6 && !containsInAnyField(sourceFields, normQuote) {
			continue
		}

		key := ptr.Kind + ":" + ptr.ID
		if seen[key] {
			continue
		}

		// Independent-event provenance check: prevent a thread and its derived
		// crystal (or duplicated imports with identical content) from counting as two events.
		eventIDs := provenanceEventKeys(ptr.Kind, ptr.ID, idx)
		duplicateEvent := false
		for _, ek := range eventIDs {
			if seenEvents[ek] {
				duplicateEvent = true
				break
			}
		}
		if duplicateEvent {
			continue
		}

		seen[key] = true
		for _, ek := range eventIDs {
			seenEvents[ek] = true
		}
		keys = append(keys, key)
		valid = append(valid, ptr)
	}
	sort.Strings(keys)
	return valid, keys
}

func hasFieldKey(m map[string][]string, k string) bool {
	_, ok := m[k]
	return ok
}

func provenanceEventKeys(kind, id string, idx retroGroundIndex) []string {
	if kind == "thread" {
		keys := []string{"src:" + id}
		if h := idx.threadContentHash[id]; h != "" {
			keys = append(keys, "content:"+h)
		}
		return keys
	}
	if kind == "crystal" {
		if srcs := idx.crystalSources[id]; len(srcs) > 0 {
			out := make([]string, 0, len(srcs)+1)
			out = append(out, "crystal:"+id)
			for _, s := range srcs {
				out = append(out, "src:"+s)
			}
			return out
		}
	}
	return []string{kind + ":" + id}
}

func anchorMatchesBenchmark(name, anchor string, benchmarks map[string]string) bool {
	normAnchor := normalizeText(anchor)
	if len(normAnchor) < 6 {
		return false
	}
	if len(benchmarks) == 0 {
		return false
	}
	if body, ok := benchmarks[strings.ToLower(strings.TrimSpace(name))]; ok {
		return strings.Contains(body, normAnchor)
	}
	// Fallback: check if anchor appears verbatim in any supplied benchmark.
	for _, body := range benchmarks {
		if strings.Contains(body, normAnchor) {
			return true
		}
	}
	return false
}

func normalizeText(s string) string {
	return strings.ToLower(normalizeWhitespace(s))
}

// normalizeWhitespace only folds runs of whitespace. Verbatim evidence checks
// use this, not normalizeText, so a changed case or wording is never treated as
// a quote from the source.
func normalizeWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func normalizeEscalationTarget(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "test", "lint", "type", "script":
		return strings.ToLower(strings.TrimSpace(s))
	default:
		return ""
	}
}

func normalizeTriageBucket(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case BucketAlreadyInternalized, "already internalized":
		return BucketAlreadyInternalized
	case BucketHighValueGapPilot, "high-value gap / pilot", "high_value_gap", "pilot":
		return BucketHighValueGapPilot
	case BucketHeavyNeedsAdapt, "heavy / needs adaptation", "needs_adaptation":
		return BucketHeavyNeedsAdapt
	case BucketNotApplicable, "not applicable":
		return BucketNotApplicable
	default:
		return ""
	}
}
