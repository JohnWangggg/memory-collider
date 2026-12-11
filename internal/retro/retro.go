// Package retro implements Mode B output (Cognitive Diff / Workflow Retro) and
// Upstream Pack Onboarding Triage. Unlike reactive Stage 1/2 friction patching,
// retro explicitly consumes smooth, zero-error recurring workflows and graph
// communities/crystals alongside curated external methodology benchmarks to
// break the Local Optimum Trap.
package retro

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/llm"
	"github.com/johnwangggg/memory-collider/internal/mem"
	"github.com/johnwangggg/memory-collider/internal/redact"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/upstream"
)

// SessionSummary is a compact representation of a recent working session,
// explicitly including smooth, zero-error recurring workflows.
type SessionSummary struct {
	ThreadID     string   `json:"thread_id"`
	Project      string   `json:"project,omitempty"`
	SpaceID      string   `json:"space_id,omitempty"`
	Outcome      string   `json:"outcome"` // "smooth" | "friction" | "mixed"
	Summary      string   `json:"summary"`
	Excerpt      string   `json:"excerpt,omitempty"`
	ReworkSpans  []string `json:"rework_spans,omitempty"`
	MessageCount int      `json:"message_count,omitempty"`
	ErrorCount   int      `json:"error_count"`
}

// Benchmark is one external methodology document or upstream skill used as a
// read-only cognitive collision reference.
type Benchmark struct {
	Upstream    string                   `json:"upstream,omitempty"`
	Name        string                   `json:"name"`
	Path        string                   `json:"path,omitempty"`
	Body        string                   `json:"body"`
	Portability *skill.PortabilityReport `json:"portability,omitempty"`
	Guard       config.UpstreamGuard     `json:"-"`
}

// CanonicalSkill summarizes a currently active local skill for retro context.
type CanonicalSkill struct {
	Name                   string `json:"name"`
	Scope                  string `json:"scope"`
	Description            string `json:"description,omitempty"`
	DisableModelInvocation bool   `json:"disable_model_invocation,omitempty"`
}

// ViolationSummary captures recurring audit violations for structural escalation.
type ViolationSummary struct {
	SkillName string `json:"skill_name"`
	RuleText  string `json:"rule_text"`
	Count     int    `json:"count"`
}

// UnobservedRule captures a long-term unobserved rule from the audit ledger.
type UnobservedRule struct {
	SkillName              string `json:"skill_name"`
	RuleText               string `json:"rule_text"`
	Runs                   int    `json:"runs"`
	DisableModelInvocation bool   `json:"disable_model_invocation,omitempty"`
}

// EvidencePointer grounds a retro finding to a real community, crystal, or thread.
type EvidencePointer struct {
	Kind  string `json:"kind"` // "community" | "crystal" | "thread"
	ID    string `json:"id"`
	Quote string `json:"quote,omitempty"`
}

// StructuralGap contrasts a recurring local habit (even zero-error) against an
// anchored clause in an external methodology benchmark.
type StructuralGap struct {
	ID              string            `json:"id,omitempty"`
	Title           string            `json:"title"`
	LocalHabit      string            `json:"local_habit"`
	BenchmarkName   string            `json:"benchmark_name"`
	BenchmarkAnchor string            `json:"benchmark_anchor"`
	Contrast        string            `json:"contrast"`
	LocalCitations  []EvidencePointer `json:"local_citations"`
	Impact          string            `json:"impact,omitempty"`
	Confidence      float64           `json:"confidence,omitempty"`
}

// MaturePrinciple highlights a recurring cross-project principle ready for
// synthesis or useful as a named human steering term.
type MaturePrinciple struct {
	Title              string            `json:"title"`
	SteeringTerm       string            `json:"steering_term,omitempty"`
	Summary            string            `json:"summary"`
	ReadyForSynthesize bool              `json:"ready_for_synthesize"`
	LocalCitations     []EvidencePointer `json:"local_citations"`
}

// StructuralEscalation recommends graduating a repeatedly violated prose rule
// into a deterministic check (test, lint, type, or script).
type StructuralEscalation struct {
	SkillName        string `json:"skill_name"`
	RuleText         string `json:"rule_text"`
	ViolationCount   int    `json:"violation_count,omitempty"`
	EscalationTarget string `json:"escalation_target"` // "test" | "lint" | "type" | "script"
	Proposal         string `json:"proposal"`
}

// StaleRule identifies a mis-scoped or long-term unobserved auto-triggered rule.
type StaleRule struct {
	SkillName string `json:"skill_name"`
	Scope     string `json:"scope,omitempty"`
	RuleText  string `json:"rule_text,omitempty"`
	Reason    string `json:"reason"` // "project_private_leak" | "unobserved_auto_rule" | "stale"
	Action    string `json:"action,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

// FollowUpAction is an explicit optional next step (never auto-applied).
type FollowUpAction struct {
	Kind      string `json:"kind"`
	Target    string `json:"target"`
	Command   string `json:"command,omitempty"`
	Rationale string `json:"rationale"`
}

// TriageEntry classifies one skill in a subscribed upstream pack into one of
// the four progressive-adoption buckets before anything is compiled.
type TriageEntry struct {
	BenchmarkName   string            `json:"benchmark_name"`
	Bucket          string            `json:"bucket"`
	Rationale       string            `json:"rationale"`
	BenchmarkAnchor string            `json:"benchmark_anchor,omitempty"`
	LocalCitations  []EvidencePointer `json:"local_citations,omitempty"`
}

// DroppedFinding records why an ungrounded or generic finding was stripped by
// the Anti-Fluff Verification Gate.
type DroppedFinding struct {
	Section string `json:"section"`
	Title   string `json:"title,omitempty"`
	Reason  string `json:"reason"`
	Detail  string `json:"detail"`
}

// Input bundles all local and external context for one retro run.
type Input struct {
	Mode            string // "retro" (default) | "triage" | "single_step"
	SourceCategory  string
	UpstreamName    string
	Graph           mem.GraphSnapshot
	Sessions        []SessionSummary
	Benchmarks      []Benchmark
	CanonicalSkills []CanonicalSkill
	TrackedSkills   []TrackedSkill
	Violations      []ViolationSummary
	UnobservedRules []UnobservedRule
}

// Options configures safety gates for Run.
type Options struct {
	PrivacySpaces   []string
	Remote          bool
	RedactionEngine *redact.Engine
}

// Report is the Mode B Cognitive Diff / Workflow Retro output.
type Report struct {
	Mode                  string                 `json:"mode"`
	Status                string                 `json:"status,omitempty"`
	SourceCategory        string                 `json:"source_category,omitempty"`
	SpaceID               string                 `json:"space_id"`
	UpstreamName          string                 `json:"upstream_name,omitempty"`
	RubricVersion         string                 `json:"rubric_version,omitempty"`
	GeneratedAt           string                 `json:"generated_at"`
	Quiet                 bool                   `json:"quiet"`
	SilenceReason         string                 `json:"silence_reason,omitempty"`
	Preview               *SingleStepPreview     `json:"preview,omitempty"`
	SingleStepCard        *SingleStepCard        `json:"single_step_card,omitempty"`
	SessionsAnalyzed      int                    `json:"sessions_analyzed"`
	SmoothSessions        int                    `json:"smooth_sessions"`
	BenchmarksScanned     int                    `json:"benchmarks_scanned"`
	BenchmarksUsed        int                    `json:"benchmarks_used"`
	QuarantinedBenchmarks []string               `json:"quarantined_benchmarks,omitempty"`
	SecurityAlerts        []upstream.Alert       `json:"security_alerts,omitempty"`
	Redaction             redact.Stats           `json:"redaction"`
	StructuralGaps        []StructuralGap        `json:"structural_gaps"`
	MaturePrinciples      []MaturePrinciple      `json:"mature_principles"`
	StructuralEscalations []StructuralEscalation `json:"structural_escalations"`
	StaleRules            []StaleRule            `json:"stale_rules"`
	FollowUpActions       []FollowUpAction       `json:"follow_up_actions"`
	UpgradeProposals      []collide.Accepted     `json:"upgrade_proposals,omitempty"`
	Triage                []TriageEntry          `json:"triage,omitempty"`
	DroppedFindings       []DroppedFinding       `json:"dropped_findings,omitempty"`
	Usage                 llm.Usage              `json:"usage,omitempty"`
}

// SystemPrompt instructs the model to perform Mode B Cognitive Diff / Workflow Retro.
const SystemPrompt = `You are Memory Collider's Cognitive Diff & Workflow Retro Analyst (Mode B).

Your mission is to break the Local Optimum Trap: compare how the user ACTUALLY works — explicitly including smooth, zero-error recurring routines — against curated external methodology benchmarks, current canonical skills, and recurring audit violations.

Hard Anti-Fluff rules:
1. Every item in structural_gaps MUST cite >= 2 DISTINCT grounded local evidence pointers (kind: "community"|"crystal"|"thread" with exact ID copied verbatim from the input) AND a VERBATIM substring in benchmark_anchor copied directly from the named benchmark's body.
2. NEVER emit generic textbook advice. Every gap must show a concrete behavioral contrast between the user's real habit and the external benchmark clause.
3. If the user's workflow already follows the benchmark with no genuine structural gap, return an EMPTY structural_gaps array ([]). A quiet report is a success.
4. NEVER recommend pruning a skill whose disable_model_invocation is true as an unobserved_auto_rule.
5. For structural_escalations, recommend concrete deterministic checks (escalation_target: "test"|"lint"|"type"|"script") when a prose rule keeps failing.
6. When mode is "triage", classify every benchmark into triage using exactly one of:
   - "already_internalized"
   - "high_value_gap_pilot"
   - "heavy_needs_adaptation"
   - "not_applicable"

Return ONLY a single JSON object matching this schema (no prose outside JSON):
{
  "structural_gaps": [
    {
      "id": "gap-1",
      "title": "Short descriptive title",
      "local_habit": "Concrete recurring local behavior observed",
      "benchmark_name": "exact-benchmark-name",
      "benchmark_anchor": "verbatim clause copied from the benchmark body",
      "contrast": "Specific difference between local habit and benchmark standard",
      "local_citations": [
        {"kind": "thread", "id": "exact-id", "quote": "brief evidence"},
        {"kind": "crystal", "id": "exact-id", "quote": "brief evidence"}
      ],
      "impact": "Why closing this gap improves engineering leverage",
      "confidence": 0.88
    }
  ],
  "mature_principles": [
    {
      "title": "Principle title",
      "steering_term": "Short memorable steering phrase",
      "summary": "Why it works across projects",
      "ready_for_synthesize": true,
      "local_citations": [
        {"kind": "community", "id": "exact-id", "quote": "brief evidence"},
        {"kind": "crystal", "id": "exact-id", "quote": "brief evidence"}
      ]
    }
  ],
  "structural_escalations": [
    {
      "skill_name": "skill-name",
      "rule_text": "Repeatedly violated rule",
      "violation_count": 3,
      "escalation_target": "test",
      "proposal": "Concrete test/lint/type/script check"
    }
  ],
  "stale_rules": [
    {
      "skill_name": "skill-name",
      "scope": "global",
      "rule_text": "Rule text",
      "reason": "project_private_leak",
      "action": "demote_to_project",
      "detail": "Why it is stale or mis-scoped"
    }
  ],
  "follow_up_actions": [
    {
      "kind": "pilot_benchmark",
      "target": "benchmark-name",
      "command": "collider adopt <path>",
      "rationale": "Optional human-reviewed next step"
    }
  ],
  "triage": [
    {
      "benchmark_name": "exact-benchmark-name",
      "bucket": "high_value_gap_pilot",
      "rationale": "Why this bucket fits",
      "benchmark_anchor": "verbatim clause",
      "local_citations": [{"kind": "thread", "id": "exact-id", "quote": "brief evidence"}]
    }
  ]
}`

type llmRetroPayload struct {
	Mode            string             `json:"mode"`
	UpstreamName    string             `json:"upstream_name,omitempty"`
	SpaceID         string             `json:"space_id"`
	Communities     []mem.Community    `json:"communities"`
	Crystals        []mem.Crystal      `json:"crystals"`
	Bridges         []mem.BridgeNode   `json:"bridges"`
	Sessions        []SessionSummary   `json:"sessions"`
	Benchmarks      []Benchmark        `json:"benchmarks"`
	CanonicalSkills []CanonicalSkill   `json:"canonical_skills,omitempty"`
	Violations      []ViolationSummary `json:"violations,omitempty"`
	UnobservedRules []UnobservedRule   `json:"unobserved_rules,omitempty"`
}

type llmRetroResponse struct {
	StructuralGaps        []StructuralGap        `json:"structural_gaps"`
	MaturePrinciples      []MaturePrinciple      `json:"mature_principles"`
	StructuralEscalations []StructuralEscalation `json:"structural_escalations"`
	StaleRules            []StaleRule            `json:"stale_rules"`
	FollowUpActions       []FollowUpAction       `json:"follow_up_actions"`
	Triage                []TriageEntry          `json:"triage,omitempty"`
}

// ErrAllBenchmarksQuarantined is returned when every provided external benchmark
// was blocked by static security scanning before reaching the LLM.
var ErrAllBenchmarksQuarantined = errors.New("security scan quarantined every external benchmark; refusing to send poisoned text to LLM")

// Run executes a Mode B Cognitive Diff / Workflow Retro run with full safety gates:
//  1. Fail-closed privacy check on GraphSnapshot and Sessions.
//  2. Static security scan (internal/upstream/scan.go) on all external benchmarks.
//  3. L1/L2 redaction on graph snapshot and sessions before any LLM call.
//  4. LLM Cognitive Diff / Triage call.
//  5. Deterministic Anti-Fluff Verification Gate.
func Run(ctx context.Context, stage llm.Stage, in Input, opts Options) (Report, error) {
	if stage == nil {
		return Report{}, errors.New("retro: LLM stage is nil")
	}
	mode := strings.TrimSpace(in.Mode)
	if mode == "" {
		mode = "retro"
	}

	// Step 1: Fail-closed privacy gate (never discard the decision).
	safeSnap, allowed := mem.SendableGraphSnapshot(in.Graph, opts.PrivacySpaces, opts.Remote)
	if !allowed {
		return Report{}, fmt.Errorf("%w: space %q is configured as a privacy space and cannot be sent to a remote gateway", llm.ErrPrivacy, in.Graph.SpaceID)
	}
	if opts.Remote && len(opts.PrivacySpaces) > 0 {
		privSet := make(map[string]bool, len(opts.PrivacySpaces))
		for _, sp := range opts.PrivacySpaces {
			privSet[strings.ToLower(strings.TrimSpace(sp))] = true
		}
		for _, sess := range in.Sessions {
			if sp := strings.ToLower(strings.TrimSpace(sess.SpaceID)); sp != "" && privSet[sp] {
				return Report{}, fmt.Errorf("%w: session %s belongs to privacy space %q and cannot be sent to a remote gateway", llm.ErrPrivacy, sess.ThreadID, sess.SpaceID)
			}
		}
	}

	// Step 2: Static security scan on all external benchmark text before any LLM sees it.
	inputBenchmarks := in.Benchmarks
	rubricVersion := ""
	if mode == ModeSingleStep {
		if len(inputBenchmarks) == 0 {
			inputBenchmarks = []Benchmark{DefaultReworkRubric()}
			rubricVersion = DefaultReworkRubricVersion
		} else {
			rubricVersion = strings.TrimSpace(inputBenchmarks[0].Name)
		}
	}
	cleanBenchmarks, alerts, quarantined, scanErr := scanBenchmarks(inputBenchmarks)
	if scanErr != nil {
		return Report{}, fmt.Errorf("scan benchmarks: %w", scanErr)
	}
	if len(inputBenchmarks) > 0 && len(cleanBenchmarks) == 0 {
		return Report{}, ErrAllBenchmarksQuarantined
	}
	enrichBenchmarkPortability(cleanBenchmarks)

	// Step 3: L1/L2 redaction on graph snapshot and sessions.
	var redactStats redact.Stats
	if opts.RedactionEngine != nil {
		safeSnap = mem.RedactGraphSnapshot(opts.RedactionEngine, safeSnap, &redactStats)
	}
	safeSessions := make([]SessionSummary, 0, len(in.Sessions))
	smoothCount := 0
	for _, sess := range in.Sessions {
		copySess := sess
		if len(sess.ReworkSpans) > 0 {
			copySess.ReworkSpans = make([]string, len(sess.ReworkSpans))
			copy(copySess.ReworkSpans, sess.ReworkSpans)
		}
		if opts.RedactionEngine != nil {
			maskedSummary, st1 := opts.RedactionEngine.Redact(copySess.Summary)
			copySess.Summary = maskedSummary
			redactStats.Add(st1)
			if copySess.Excerpt != "" {
				maskedExcerpt, st2 := opts.RedactionEngine.Redact(copySess.Excerpt)
				copySess.Excerpt = maskedExcerpt
				redactStats.Add(st2)
			}
			for i, span := range copySess.ReworkSpans {
				maskedSpan, st3 := opts.RedactionEngine.Redact(span)
				copySess.ReworkSpans[i] = maskedSpan
				redactStats.Add(st3)
			}
		}
		if copySess.ErrorCount == 0 || strings.EqualFold(copySess.Outcome, "smooth") {
			smoothCount++
		}
		safeSessions = append(safeSessions, copySess)
	}

	report := Report{
		Mode:                  mode,
		Status:                singleStepStatus(mode, SingleStepStatusSilent),
		SourceCategory:        in.SourceCategory,
		SpaceID:               safeSnap.SpaceID,
		UpstreamName:          in.UpstreamName,
		RubricVersion:         rubricVersion,
		GeneratedAt:           time.Now().UTC().Format(time.RFC3339),
		Quiet:                 true,
		SessionsAnalyzed:      len(safeSessions),
		SmoothSessions:        smoothCount,
		BenchmarksScanned:     len(inputBenchmarks),
		BenchmarksUsed:        len(cleanBenchmarks),
		QuarantinedBenchmarks: quarantined,
		SecurityAlerts:        alerts,
		Redaction:             redactStats,
		StructuralGaps:        []StructuralGap{},
		MaturePrinciples:      []MaturePrinciple{},
		StructuralEscalations: []StructuralEscalation{},
		StaleRules:            []StaleRule{},
		FollowUpActions:       []FollowUpAction{},
		Triage:                []TriageEntry{},
		DroppedFindings:       []DroppedFinding{},
	}

	if mode == ModeSingleStep {
		if len(safeSessions) == 0 && len(safeSnap.Communities) == 0 && len(safeSnap.Crystals) == 0 {
			report.SilenceReason = SilenceInsufficientEvidence
			return report, nil
		}
	} else if len(cleanBenchmarks) == 0 && len(safeSnap.Communities) == 0 && len(safeSnap.Crystals) == 0 && len(safeSessions) == 0 {
		return report, nil
	}

	// Step 4: Call LLM stage with redacted local context + budget-compacted scanned benchmarks.
	// Security scanning and portability/dependency analysis already ran on the
	// full benchmark bodies above; compacting long skill bodies (e.g. 100KB+
	// reference docs) prevents 100k-token single-shot prompts from timing out.
	if mode == ModeSingleStep {
		promptBenchmarks := compactBenchmarksForPrompt(cleanBenchmarks, 1800)
		payloadBytes, err := json.Marshal(llmRetroPayload{
			Mode:            mode,
			UpstreamName:    in.UpstreamName,
			SpaceID:         safeSnap.SpaceID,
			Communities:     safeSnap.Communities,
			Crystals:        safeSnap.Crystals,
			Bridges:         safeSnap.Bridges,
			Sessions:        safeSessions,
			Benchmarks:      promptBenchmarks,
			CanonicalSkills: in.CanonicalSkills,
			Violations:      in.Violations,
			UnobservedRules: in.UnobservedRules,
		})
		if err != nil {
			return Report{}, fmt.Errorf("marshal retro payload: %w", err)
		}
		raw, err := stage.Call(ctx, SingleStepSystemPrompt, string(payloadBytes), safeSnap.SpaceID)
		if err != nil {
			return Report{}, err
		}
		if reporter, ok := stage.(llm.UsageReporter); ok {
			report.Usage = reporter.UsageReport()
		}
		parsedCard, parseErr := parseLLMSingleStepResponse(raw)
		if parseErr != nil {
			return Report{}, fmt.Errorf("parse single-step retro response: %w", parseErr)
		}
		card, silenceReason, dropped := ApplySingleStepGate(parsedCard, rubricVersion, safeSnap, safeSessions, cleanBenchmarks)
		if dropped != nil {
			report.DroppedFindings = dropped
		}
		if card != nil {
			report.SingleStepCard = card
			report.Status = SingleStepStatusCard
			report.Quiet = false
		} else {
			report.SilenceReason = silenceReason
			report.Quiet = true
		}
		return report, nil
	}

	// For large external packs (> maxBenchmarksPerBatch skills, e.g. 46-skill
	// language suites), chunk benchmarks into sequential batches so each LLM call
	// stays well below gateway timeouts and output token limits, then merge and
	// deduplicate the gated findings deterministically.
	batches := chunkBenchmarks(cleanBenchmarks, maxBenchmarksPerBatch)
	bodyBudget := 1800
	if len(batches) > 1 {
		bodyBudget = 900
	}
	merger := newRetroBatchMerger()
	for bIdx, batch := range batches {
		promptBenchmarks := compactBenchmarksForPrompt(batch, bodyBudget)
		violations := in.Violations
		unobserved := in.UnobservedRules
		if bIdx > 0 {
			violations = nil
			unobserved = nil
		}
		payloadBytes, err := json.Marshal(llmRetroPayload{
			Mode:            mode,
			UpstreamName:    in.UpstreamName,
			SpaceID:         safeSnap.SpaceID,
			Communities:     safeSnap.Communities,
			Crystals:        safeSnap.Crystals,
			Bridges:         safeSnap.Bridges,
			Sessions:        safeSessions,
			Benchmarks:      promptBenchmarks,
			CanonicalSkills: in.CanonicalSkills,
			Violations:      violations,
			UnobservedRules: unobserved,
		})
		if err != nil {
			return Report{}, fmt.Errorf("marshal retro payload: %w", err)
		}
		raw, err := stage.Call(ctx, SystemPrompt, string(payloadBytes), safeSnap.SpaceID)
		if err != nil {
			return Report{}, err
		}
		parsed, err := parseLLMRetroResponse(raw)
		if err != nil {
			return Report{}, fmt.Errorf("parse retro response: %w", err)
		}
		// Step 5: Deterministic Anti-Fluff Verification Gate per batch.
		gated, dropped := ApplyAntiFluffGate(parsed, safeSnap, safeSessions, batch, in.CanonicalSkills)
		merger.add(&report, gated, dropped)
	}
	if reporter, ok := stage.(llm.UsageReporter); ok {
		report.Usage = reporter.UsageReport()
	}
	if upgrades := ComputeThreeWayUpgradesWithStage(ctx, in.TrackedSkills, safeSnap, safeSessions, stage); len(upgrades) > 0 {
		report.UpgradeProposals = upgrades
	}
	report.Quiet = len(report.StructuralGaps) == 0 &&
		len(report.MaturePrinciples) == 0 &&
		len(report.StructuralEscalations) == 0 &&
		len(report.StaleRules) == 0 &&
		len(report.Triage) == 0 &&
		len(report.UpgradeProposals) == 0
	return report, nil
}

const maxBenchmarksPerBatch = 16

func chunkBenchmarks(items []Benchmark, batchSize int) [][]Benchmark {
	if len(items) == 0 || batchSize <= 0 || len(items) <= batchSize {
		return [][]Benchmark{items}
	}
	var batches [][]Benchmark
	for start := 0; start < len(items); start += batchSize {
		end := start + batchSize
		if end > len(items) {
			end = len(items)
		}
		batches = append(batches, items[start:end])
	}
	return batches
}

type retroBatchMerger struct {
	seenTriage     map[string]bool
	seenGap        map[string]bool
	seenPrinciple  map[string]bool
	seenEscalation map[string]bool
	seenStale      map[string]bool
	seenAction     map[string]bool
}

func newRetroBatchMerger() *retroBatchMerger {
	return &retroBatchMerger{
		seenTriage:     map[string]bool{},
		seenGap:        map[string]bool{},
		seenPrinciple:  map[string]bool{},
		seenEscalation: map[string]bool{},
		seenStale:      map[string]bool{},
		seenAction:     map[string]bool{},
	}
}

func (m *retroBatchMerger) add(report *Report, gated llmRetroResponse, dropped []DroppedFinding) {
	for _, entry := range gated.Triage {
		key := strings.ToLower(strings.TrimSpace(entry.BenchmarkName))
		if key == "" || m.seenTriage[key] {
			continue
		}
		m.seenTriage[key] = true
		report.Triage = append(report.Triage, entry)
	}
	for _, gap := range gated.StructuralGaps {
		key := normalizeText(gap.Title) + "|" + strings.ToLower(strings.TrimSpace(gap.BenchmarkName))
		if m.seenGap[key] {
			continue
		}
		m.seenGap[key] = true
		report.StructuralGaps = append(report.StructuralGaps, gap)
	}
	for _, p := range gated.MaturePrinciples {
		key := normalizeText(p.Title)
		if key == "" || m.seenPrinciple[key] {
			continue
		}
		m.seenPrinciple[key] = true
		report.MaturePrinciples = append(report.MaturePrinciples, p)
	}
	for _, esc := range gated.StructuralEscalations {
		key := strings.ToLower(strings.TrimSpace(esc.SkillName)) + "|" + normalizeText(esc.RuleText)
		if m.seenEscalation[key] {
			continue
		}
		m.seenEscalation[key] = true
		report.StructuralEscalations = append(report.StructuralEscalations, esc)
	}
	for _, stale := range gated.StaleRules {
		key := strings.ToLower(strings.TrimSpace(stale.SkillName)) + "|" + normalizeText(stale.RuleText)
		if m.seenStale[key] {
			continue
		}
		m.seenStale[key] = true
		report.StaleRules = append(report.StaleRules, stale)
	}
	for _, act := range gated.FollowUpActions {
		key := strings.ToLower(strings.TrimSpace(act.Kind)) + "|" + strings.ToLower(strings.TrimSpace(act.Target))
		if m.seenAction[key] {
			continue
		}
		m.seenAction[key] = true
		report.FollowUpActions = append(report.FollowUpActions, act)
	}
	if len(dropped) > 0 {
		report.DroppedFindings = append(report.DroppedFindings, dropped...)
	}
}

func enrichBenchmarkPortability(benchmarks []Benchmark) {
	if len(benchmarks) == 0 {
		return
	}
	skills := make([]skill.Skill, 0, len(benchmarks))
	for _, bm := range benchmarks {
		skills = append(skills, skill.Skill{Name: bm.Name, Base: bm.Body, Body: bm.Body})
	}
	graph := skill.AnalyzePack(skills)
	for i := range benchmarks {
		if rep, ok := graph.Nodes[benchmarks[i].Name]; ok {
			copyRep := rep
			benchmarks[i].Portability = &copyRep
		}
	}
}

func compactBenchmarksForPrompt(items []Benchmark, maxBodyRunes int) []Benchmark {
	if len(items) == 0 || maxBodyRunes <= 0 {
		return items
	}
	out := make([]Benchmark, len(items))
	for i, item := range items {
		copyItem := item
		runes := []rune(copyItem.Body)
		if len(runes) > maxBodyRunes {
			head := strings.TrimSpace(string(runes[:maxBodyRunes]))
			// Preserve section outline beyond the head so triage still sees the full scope.
			var headings []string
			for _, line := range strings.Split(string(runes[maxBodyRunes:]), "\n") {
				t := strings.TrimSpace(line)
				if strings.HasPrefix(t, "#") && len(headings) < 12 {
					headings = append(headings, t)
				}
			}
			var b strings.Builder
			b.WriteString(head)
			b.WriteString(fmt.Sprintf("\n\n[... truncated for prompt budget: showing %d of %d chars", maxBodyRunes, len(runes)))
			if len(headings) > 0 {
				b.WriteString("; remaining headings: ")
				b.WriteString(strings.Join(headings, " | "))
			}
			b.WriteString(" ...]")
			copyItem.Body = b.String()
		}
		out[i] = copyItem
	}
	return out
}

func scanBenchmarks(benchmarks []Benchmark) (clean []Benchmark, allAlerts []upstream.Alert, quarantined []string, err error) {
	for _, bm := range benchmarks {
		upName := bm.Upstream
		if upName == "" {
			upName = "external-benchmark"
		}
		fetched := upstream.Fetched{
			Name: upName,
			Skills: []upstream.Skill{
				{
					Name: bm.Name,
					Content: map[string]string{
						upstream.SkillFileName: bm.Body,
					},
				},
			},
		}
		alerts, scanErr := upstream.ScanSkills(fetched, bm.Guard)
		if scanErr != nil {
			return nil, allAlerts, quarantined, scanErr
		}
		allAlerts = append(allAlerts, alerts...)
		bad := upstream.QuarantinedSkills(alerts)
		if bad[bm.Name] {
			quarantined = append(quarantined, bm.Name)
			continue
		}
		clean = append(clean, bm)
	}
	return clean, allAlerts, quarantined, nil
}

func parseLLMRetroResponse(raw json.RawMessage) (llmRetroResponse, error) {
	cleaned := strings.TrimSpace(string(raw))
	if strings.HasPrefix(cleaned, "```") {
		if idx := strings.IndexByte(cleaned, '\n'); idx >= 0 {
			cleaned = cleaned[idx+1:]
		}
		cleaned = strings.TrimSuffix(strings.TrimSpace(cleaned), "```")
		cleaned = strings.TrimSpace(cleaned)
	}
	var resp llmRetroResponse
	if err := json.Unmarshal([]byte(cleaned), &resp); err != nil {
		return llmRetroResponse{}, err
	}
	return resp, nil
}

// FormatMarkdown renders the human-first Mode B Cognitive Diff report.
func FormatMarkdown(r Report) string {
	if r.Mode == ModeSingleStep {
		return formatSingleStepMarkdown(r)
	}
	var b strings.Builder
	title := "Cognitive Diff & Workflow Retro"
	if r.Mode == "triage" && r.UpstreamName != "" {
		title = fmt.Sprintf("Upstream Pack Onboarding Triage (`%s`)", r.UpstreamName)
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	fmt.Fprintf(&b, "- Generated: %s\n", r.GeneratedAt)
	if r.SpaceID != "" {
		fmt.Fprintf(&b, "- Space: `%s`\n", r.SpaceID)
	}
	fmt.Fprintf(&b, "- Sessions analyzed: %d (%d smooth / zero-error)\n", r.SessionsAnalyzed, r.SmoothSessions)
	fmt.Fprintf(&b, "- External benchmarks: %d scanned, %d clean", r.BenchmarksScanned, r.BenchmarksUsed)
	if len(r.QuarantinedBenchmarks) > 0 {
		fmt.Fprintf(&b, ", %d quarantined (%s)", len(r.QuarantinedBenchmarks), strings.Join(r.QuarantinedBenchmarks, ", "))
	}
	b.WriteString("\n")
	if r.Redaction.Total() > 0 {
		fmt.Fprintf(&b, "- Redaction: %d sensitive span(s) masked before LLM call\n", r.Redaction.Total())
	}
	b.WriteString("\n")

	if r.Quiet {
		b.WriteString("_Quiet retro: no grounded structural workflow gaps or escalations surfaced against the supplied benchmarks._\n\n")
		if len(r.DroppedFindings) > 0 {
			fmt.Fprintf(&b, "_Anti-fluff gate dropped %d ungrounded/generic candidate(s)._\n\n", len(r.DroppedFindings))
		}
		return b.String()
	}

	if len(r.Triage) > 0 {
		b.WriteString("## Upstream Pack Onboarding Triage\n\n")
		for _, t := range r.Triage {
			fmt.Fprintf(&b, "- **`%s`** -> `%s`: %s\n", t.BenchmarkName, t.Bucket, t.Rationale)
		}
		b.WriteString("\n")
	}

	b.WriteString("## 1. Structural Workflow Gaps\n\n")
	if len(r.StructuralGaps) == 0 {
		b.WriteString("_None._\n\n")
	} else {
		for i, g := range r.StructuralGaps {
			fmt.Fprintf(&b, "### %d. %s\n\n", i+1, g.Title)
			fmt.Fprintf(&b, "- **Local habit:** %s\n", g.LocalHabit)
			fmt.Fprintf(&b, "- **Benchmark (`%s`):** \"%s\"\n", g.BenchmarkName, g.BenchmarkAnchor)
			fmt.Fprintf(&b, "- **Contrast:** %s\n", g.Contrast)
			if g.Impact != "" {
				fmt.Fprintf(&b, "- **Impact:** %s\n", g.Impact)
			}
			b.WriteString("- **Local evidence:**\n")
			for _, c := range g.LocalCitations {
				if c.Quote != "" {
					fmt.Fprintf(&b, "  - `%s:%s` — %s\n", c.Kind, c.ID, c.Quote)
				} else {
					fmt.Fprintf(&b, "  - `%s:%s`\n", c.Kind, c.ID)
				}
			}
			b.WriteString("\n")
		}
	}

	b.WriteString("## 2. Mature Cross-Project Principles & Steering Vocabulary\n\n")
	if len(r.MaturePrinciples) == 0 {
		b.WriteString("_None._\n\n")
	} else {
		for _, p := range r.MaturePrinciples {
			term := ""
			if p.SteeringTerm != "" {
				term = fmt.Sprintf(" (`%s`)", p.SteeringTerm)
			}
			fmt.Fprintf(&b, "- **%s**%s: %s\n", p.Title, term, p.Summary)
		}
		b.WriteString("\n")
	}

	b.WriteString("## 3. Structural Escalation Candidates\n\n")
	if len(r.StructuralEscalations) == 0 {
		b.WriteString("_None._\n\n")
	} else {
		for _, e := range r.StructuralEscalations {
			fmt.Fprintf(&b, "- **`%s`** -> escalate to `%s`: %s (rule: %s)\n", e.SkillName, e.EscalationTarget, e.Proposal, e.RuleText)
		}
		b.WriteString("\n")
	}

	b.WriteString("## 4. Stale / Mis-scoped Rules\n\n")
	if len(r.StaleRules) == 0 {
		b.WriteString("_None._\n\n")
	} else {
		for _, s := range r.StaleRules {
			fmt.Fprintf(&b, "- **`%s`** [%s]: %s\n", s.SkillName, s.Reason, s.Detail)
		}
		b.WriteString("\n")
	}

	b.WriteString("## 5. Optional Follow-Up Actions\n\n")
	if len(r.FollowUpActions) == 0 {
		b.WriteString("_None._\n\n")
	} else {
		for _, a := range r.FollowUpActions {
			cmdHint := ""
			if a.Command != "" {
				cmdHint = fmt.Sprintf(" (`%s`)", a.Command)
			}
			fmt.Fprintf(&b, "- **%s** `%s`%s: %s\n", a.Kind, a.Target, cmdHint, a.Rationale)
		}
		b.WriteString("\n")
	}

	return b.String()
}
