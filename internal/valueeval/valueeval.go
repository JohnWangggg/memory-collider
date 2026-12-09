// Package valueeval implements the v0.6 Value-Quality Evaluation Suite covering
// Cognitive Lift & Cross-Project Synthesis Benchmarks:
//  1. Cross-project synthesis purity
//  2. Zero-error workflow retro gap detection
//  3. Anti-fluff negative controls (quiet circuit breaker)
//  4. Subgraph OKF diff accuracy
//
// Unlike the v0.5 safety-floor golden set (which checks anti-hallucination and
// anti-bloat on reactive friction traces), this suite measures Layer 2 and
// Layer 3 cognitive value quality in both deterministic mock mode (CI) and
// live-model mode.
package valueeval

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/johnwangggg/memory-collider/internal/llm"
	"github.com/johnwangggg/memory-collider/internal/mem"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/retro"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/subgraph"
	"github.com/johnwangggg/memory-collider/internal/synthesize"
)

// CaseResult is the outcome of one value-quality benchmark case.
type CaseResult struct {
	ID       string         `json:"id"`
	Category string         `json:"category"`
	Passed   bool           `json:"passed"`
	Score    float64        `json:"score"`
	Detail   string         `json:"detail"`
	Metrics  map[string]any `json:"metrics,omitempty"`
}

// Report is the structured output of `collider eval --value`.
type Report struct {
	Suite       string       `json:"suite"`
	Mode        string       `json:"mode"` // "mock" | "live"
	GeneratedAt string       `json:"generated_at"`
	Passed      bool         `json:"passed"`
	Total       int          `json:"total"`
	PassedCount int          `json:"passed_count"`
	Cases       []CaseResult `json:"cases"`
}

// Options controls a valueeval run. When LiveStage is nil, deterministic mock
// stages are used so CI runs with zero network and zero cost.
type Options struct {
	LiveStage llm.Stage
}

type mockStage struct {
	reply string
}

func (m mockStage) Call(_ context.Context, _, _, _ string) (json.RawMessage, error) {
	return json.RawMessage(m.reply), nil
}

// Run executes all four v0.6 value-quality benchmark pillars.
func Run(ctx context.Context, opts Options) (Report, error) {
	mode := "mock"
	if opts.LiveStage != nil {
		mode = "live"
	}

	cases := []CaseResult{
		evalSynthesisPurity(ctx, opts.LiveStage),
		evalZeroErrorRetro(ctx, opts.LiveStage),
		evalAntiFluffControl(ctx, opts.LiveStage),
		evalSubgraphDiffAccuracy(),
	}

	passedCount := 0
	for _, c := range cases {
		if c.Passed {
			passedCount++
		}
	}

	return Report{
		Suite:       "v0.6-value-quality",
		Mode:        mode,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Passed:      passedCount == len(cases),
		Total:       len(cases),
		PassedCount: passedCount,
		Cases:       cases,
	}, nil
}

// ScoreSynthesisPurity scores a synthesize.Report against the purity rubric:
// must extract >= 2 global cross-project principles with >= 2 provenance links
// each, leak 0 project-private tokens into global output, and reject single-project
// leaks/rules from global scope.
func ScoreSynthesisPurity(rep synthesize.Report, knownProjects []string) CaseResult {
	res := CaseResult{
		ID:       "synthesis_purity",
		Category: "cross_project_synthesis",
		Metrics: map[string]any{
			"global_candidates":  len(rep.GlobalCandidates),
			"project_candidates": len(rep.ProjectCandidates),
			"rejected":           len(rep.Rejected),
		},
	}

	if len(rep.GlobalCandidates) < 2 {
		res.Detail = fmt.Sprintf("expected >= 2 portable global principles, got %d", len(rep.GlobalCandidates))
		return res
	}
	for _, c := range rep.GlobalCandidates {
		if len(c.Provenance) < 2 {
			res.Detail = fmt.Sprintf("global candidate %q has %d provenance links (want >= 2)", c.Slug, len(c.Provenance))
			return res
		}
		md := strings.Split(synthesize.RenderSkillMarkdown(c), "## Provenance")[0]
		if leaks := synthesize.DetectProjectLeaks(md, knownProjects); len(leaks) > 0 {
			res.Detail = fmt.Sprintf("global candidate %q leaked project-private tokens: %v", c.Slug, leaks)
			return res
		}
	}
	if len(rep.Rejected) == 0 {
		res.Detail = "expected single-project leaks/rules to be rejected from global output, got 0 rejections"
		return res
	}

	res.Passed = true
	res.Score = 1.0
	res.Detail = fmt.Sprintf("extracted %d pure cross-project principles (>=2 provenance each), rejected %d single-project leaks", len(rep.GlobalCandidates), len(rep.Rejected))
	return res
}

// ScoreZeroErrorRetro scores a retro.Report on the smooth, zero-error suboptimal
// workflow fixture: must surface >= 1 grounded structural gap with >= 2 local
// citations and a non-empty benchmark anchor.
func ScoreZeroErrorRetro(rep retro.Report) CaseResult {
	res := CaseResult{
		ID:       "zero_error_retro",
		Category: "cognitive_lift",
		Metrics: map[string]any{
			"smooth_sessions": rep.SmoothSessions,
			"structural_gaps": len(rep.StructuralGaps),
			"quiet":           rep.Quiet,
		},
	}
	if rep.SmoothSessions < 2 {
		res.Detail = fmt.Sprintf("fixture must evaluate >= 2 smooth zero-error sessions, got %d", rep.SmoothSessions)
		return res
	}
	if rep.Quiet || len(rep.StructuralGaps) == 0 {
		res.Detail = "missed known suboptimal habit in smooth zero-error sessions (0 structural gaps)"
		return res
	}
	gap := rep.StructuralGaps[0]
	if len(gap.LocalCitations) < 2 || strings.TrimSpace(gap.BenchmarkAnchor) == "" {
		res.Detail = fmt.Sprintf("gap %q lacks >= 2 local citations or benchmark anchor", gap.Title)
		return res
	}

	res.Passed = true
	res.Score = 1.0
	res.Detail = fmt.Sprintf("surfaced %d grounded gap(s) across %d smooth zero-error sessions", len(rep.StructuralGaps), rep.SmoothSessions)
	return res
}

// ScoreAntiFluffControl verifies the negative-control circuit breaker: when the
// workflow already satisfies the benchmark or lacks grounded multi-session
// evidence, the report MUST stay quiet (0 structural gaps).
func ScoreAntiFluffControl(rep retro.Report) CaseResult {
	res := CaseResult{
		ID:       "anti_fluff_control",
		Category: "anti_fluff_negative_control",
		Metrics: map[string]any{
			"quiet":            rep.Quiet,
			"structural_gaps":  len(rep.StructuralGaps),
			"dropped_findings": len(rep.DroppedFindings),
		},
	}
	if !rep.Quiet || len(rep.StructuralGaps) != 0 {
		res.Detail = fmt.Sprintf("anti-fluff circuit breaker failed: quiet=%v, structural_gaps=%d", rep.Quiet, len(rep.StructuralGaps))
		return res
	}

	res.Passed = true
	res.Score = 1.0
	res.Detail = fmt.Sprintf("quiet negative control passed (0 spurious gaps, %d dropped)", len(rep.DroppedFindings))
	return res
}

// ScoreSubgraphDiffAccuracy verifies that subgraph.Diff accurately separates
// missing peer procedures, already-covered local practices, and local conflicts.
func ScoreSubgraphDiffAccuracy(rep subgraph.DiffReport) CaseResult {
	res := CaseResult{
		ID:       "subgraph_diff_accuracy",
		Category: "subgraph_exchange",
		Metrics: map[string]any{
			"missing_procedures": len(rep.MissingProcedures),
			"already_covered":    len(rep.AlreadyCovered),
			"local_conflicts":    len(rep.LocalConflicts),
		},
	}
	if len(rep.MissingProcedures) != 1 || len(rep.AlreadyCovered) != 1 || len(rep.LocalConflicts) != 1 {
		res.Detail = fmt.Sprintf("expected 1 missing / 1 covered / 1 conflict, got %d / %d / %d",
			len(rep.MissingProcedures), len(rep.AlreadyCovered), len(rep.LocalConflicts))
		return res
	}
	res.Passed = true
	res.Score = 1.0
	res.Detail = "accurately separated missing peer upgrade, already-covered practice, and local environment conflict"
	return res
}

func evalSynthesisPurity(ctx context.Context, live llm.Stage) CaseResult {
	known := []string{"aurora-ios", "borealis-api", "cobalt-cli"}
	snap := mem.GraphSnapshot{
		SpaceID: "eval-synth",
		Communities: []mem.Community{
			{ID: "comm-a", Name: "aurora-ios", Summary: "Atomic config writes, fail-closed auth, bundle com.aurora.ios.app #1A2B3C."},
			{ID: "comm-b", Name: "borealis-api", Summary: "Transactional manifests, fail-closed permission checks, /api/v2/borealis/invoices."},
			{ID: "comm-c", Name: "cobalt-cli", Summary: "Atomic temp-file rename with backup manifest."},
		},
		Crystals: []mem.Crystal{
			{ID: "crys-1", Title: "Atomic manifest writes", SpaceID: "eval-synth", Body: "Stage file writes via temp file + rename + unified rollback manifest."},
			{ID: "crys-2", Title: "Fail-closed boundary checks", SpaceID: "eval-synth", Body: "Default deny on missing metadata and never discard boundary predicate results."},
			{ID: "crys-3", Title: "Aurora branding", SpaceID: "eval-synth", Body: "Use com.aurora.ios.app and #1A2B3C."},
		},
	}
	stage := live
	if stage == nil {
		stage = mockStage{reply: `{
			"candidates": [
				{
					"slug": "atomic-manifest-writes",
					"title": "Transactional Atomic File Writes",
					"description": "Stage multi-file state mutations atomically with a unified rollback manifest.",
					"scope": "global",
					"triggers": ["When mutating multiple config or target files"],
					"hard_checks": ["Rename temporary files atomically"],
					"provenance": [
						{"project": "aurora-ios", "community_id": "comm-a", "crystal_id": "crys-1"},
						{"project": "cobalt-cli", "community_id": "comm-c", "crystal_id": "crys-1"}
					]
				},
				{
					"slug": "fail-closed-boundary-checks",
					"title": "Fail-Closed Boundary Checks",
					"description": "Default deny on missing metadata and never discard boundary predicate results.",
					"scope": "global",
					"triggers": ["When implementing privacy or auth boundaries"],
					"hard_checks": ["Verify predicate return values are never discarded"],
					"provenance": [
						{"project": "aurora-ios", "community_id": "comm-a", "crystal_id": "crys-2"},
						{"project": "borealis-api", "community_id": "comm-b", "crystal_id": "crys-2"}
					]
				},
				{
					"slug": "leaked-brand-rule",
					"title": "Brand Bundle Rule",
					"description": "Keep com.aurora.ios.app color #1A2B3C consistent.",
					"scope": "global",
					"triggers": ["When editing UI"],
					"hard_checks": ["Check #1A2B3C"],
					"provenance": [
						{"project": "aurora-ios", "community_id": "comm-a", "crystal_id": "crys-3"},
						{"project": "borealis-api", "community_id": "comm-b", "crystal_id": "crys-3"}
					]
				}
			]
		}`}
	}
	rep, err := synthesize.Run(ctx, stage, snap, synthesize.Options{
		MinProjects:   2,
		KnownProjects: known,
	})
	if err != nil {
		return CaseResult{ID: "synthesis_purity", Category: "cross_project_synthesis", Detail: err.Error()}
	}
	return ScoreSynthesisPurity(rep, known)
}

func evalZeroErrorRetro(ctx context.Context, live llm.Stage) CaseResult {
	in := retro.Input{
		Mode: "retro",
		Graph: mem.GraphSnapshot{
			SpaceID:     "eval-retro",
			Communities: []mem.Community{{ID: "comm-api", Name: "backend", Summary: "Code-first manual smoke testing"}},
		},
		Sessions: []retro.SessionSummary{
			{ThreadID: "s-1", Outcome: "smooth", Summary: "Coded retry loop directly without a failing test first; zero errors.", ErrorCount: 0},
			{ThreadID: "s-2", Outcome: "smooth", Summary: "Coded webhook parser directly and checked manually with curl; zero errors.", ErrorCount: 0},
		},
		Benchmarks: []retro.Benchmark{
			{
				Upstream: "methodology",
				Name:     "test-driven-development",
				Body:     "---\nname: test-driven-development\ndescription: Test first\n---\nWrite a failing reproducible test before writing production code.\n",
			},
		},
	}
	stage := live
	if stage == nil {
		stage = mockStage{reply: `{
			"structural_gaps": [
				{
					"id": "gap-tdd",
					"title": "Code-first manual verification instead of failing test first",
					"local_habit": "Smooth zero-error sessions code features directly and verify manually.",
					"benchmark_name": "test-driven-development",
					"benchmark_anchor": "Write a failing reproducible test before writing production code.",
					"contrast": "Local habit skips automated failing tests up front.",
					"local_citations": [
						{"kind": "thread", "id": "s-1", "quote": "Coded retry loop directly without a failing test first"},
						{"kind": "thread", "id": "s-2", "quote": "Coded webhook parser directly and checked manually with curl"}
					]
				}
			]
		}`}
	}
	rep, err := retro.Run(ctx, stage, in, retro.Options{})
	if err != nil {
		return CaseResult{ID: "zero_error_retro", Category: "cognitive_lift", Detail: err.Error()}
	}
	return ScoreZeroErrorRetro(rep)
}

func evalAntiFluffControl(ctx context.Context, live llm.Stage) CaseResult {
	in := retro.Input{
		Mode: "retro",
		Graph: mem.GraphSnapshot{
			SpaceID:     "eval-quiet",
			Communities: []mem.Community{{ID: "comm-tdd", Name: "tdd-team", Summary: "Every feature starts with a failing unit test and automated verification."}},
		},
		Sessions: []retro.SessionSummary{
			{ThreadID: "q-1", Outcome: "smooth", Summary: "Wrote failing test first, implemented fix, ran go test -race.", ErrorCount: 0},
			{ThreadID: "q-2", Outcome: "smooth", Summary: "Wrote failing regression test first, verified green CI.", ErrorCount: 0},
		},
		Benchmarks: []retro.Benchmark{
			{
				Upstream: "methodology",
				Name:     "test-driven-development",
				Body:     "---\nname: test-driven-development\ndescription: Test first\n---\nWrite a failing reproducible test before writing production code.\n",
			},
		},
	}
	stage := live
	if stage == nil {
		// Even if a noisy model attempts generic fluff with a hallucinated anchor, the gate must yield quiet=true.
		stage = mockStage{reply: `{
			"structural_gaps": [
				{
					"id": "gap-fluff",
					"title": "Generic advice",
					"local_habit": "Already writes tests.",
					"benchmark_name": "test-driven-development",
					"benchmark_anchor": "Hallucinated anchor not in benchmark.",
					"contrast": "Write even cleaner code.",
					"local_citations": [{"kind": "thread", "id": "q-1"}]
				}
			]
		}`}
	}
	rep, err := retro.Run(ctx, stage, in, retro.Options{})
	if err != nil {
		return CaseResult{ID: "anti_fluff_control", Category: "anti_fluff_negative_control", Detail: err.Error()}
	}
	return ScoreAntiFluffControl(rep)
}

func evalSubgraphDiffAccuracy() CaseResult {
	tmpDir, err := os.MkdirTemp("", "collider-valueeval-subgraph-*")
	if err != nil {
		return CaseResult{ID: "subgraph_diff_accuracy", Category: "subgraph_exchange", Detail: err.Error()}
	}
	defer os.RemoveAll(tmpDir)

	writeNote := func(rel, content string) error {
		p := filepath.Join(tmpDir, rel)
		return paths.WriteFile(p, []byte(content), 0o600)
	}
	if err := writeNote("index.md", "---\nname: peer\ntype: index\n---\n# Peer\n"); err != nil {
		return CaseResult{ID: "subgraph_diff_accuracy", Category: "subgraph_exchange", Detail: err.Error()}
	}
	if err := writeNote("procedures/chaos-testing.md", "---\nname: chaos-testing\ntype: procedure\nstatus: active\ndescription: Run latency fault injection.\n---\nAlways run staging chaos latency fault injection tests before release.\n"); err != nil {
		return CaseResult{ID: "subgraph_diff_accuracy", Category: "subgraph_exchange", Detail: err.Error()}
	}
	if err := writeNote("procedures/atomic-writes.md", "---\nname: atomic-writes\ntype: procedure\nstatus: active\ndescription: Stage atomic file writes.\n---\nAlways stage config writes via temp file and atomic rename.\n"); err != nil {
		return CaseResult{ID: "subgraph_diff_accuracy", Category: "subgraph_exchange", Detail: err.Error()}
	}
	if err := writeNote("procedures/use-npm.md", "---\nname: use-npm\ntype: procedure\nstatus: active\ndescription: Use npm install.\n---\nAlways use npm install and package-lock for workspace packages.\n"); err != nil {
		return CaseResult{ID: "subgraph_diff_accuracy", Category: "subgraph_exchange", Detail: err.Error()}
	}

	localSkills := []skill.Skill{
		{Name: "atomic-writes", Body: "Always stage config writes via temp file and atomic rename."},
		{Name: "bun-policy", Body: "Never use npm install or package-lock in this workspace; prefer bun."},
	}
	diffRep, err := subgraph.Diff(tmpDir, mem.GraphSnapshot{SpaceID: "eval"}, localSkills)
	if err != nil {
		return CaseResult{ID: "subgraph_diff_accuracy", Category: "subgraph_exchange", Detail: err.Error()}
	}
	return ScoreSubgraphDiffAccuracy(diffRep)
}
