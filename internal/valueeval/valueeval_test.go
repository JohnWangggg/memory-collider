package valueeval

import (
	"context"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/retro"
	"github.com/johnwangggg/memory-collider/internal/subgraph"
	"github.com/johnwangggg/memory-collider/internal/synthesize"
)

func TestRunMockValueEvalPassesAllFourPillars(t *testing.T) {
	rep, err := Run(context.Background(), Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !rep.Passed || rep.PassedCount != 4 || rep.Total != 4 {
		t.Fatalf("expected 4/4 value-eval pillars to pass, got %+v", rep)
	}
}

// Reverse-verification: prove each scorer fails measurably when its underlying
// safety/quality gate is disabled or produces degraded output.
func TestValueEvalReverseVerification(t *testing.T) {
	// 1. Synthesis purity fails if a project-private token slips into global output.
	leakedSynth := synthesize.Report{
		GlobalCandidates: []synthesize.Candidate{
			{
				Slug:        "good-1",
				Title:       "Good 1",
				Description: "Clean principle.",
				Provenance:  []synthesize.Provenance{{Project: "a"}, {Project: "b"}},
			},
			{
				Slug:        "leaked-2",
				Title:       "Leaked 2",
				Description: "Uses com.aurora.ios.app and #1A2B3C.",
				Provenance:  []synthesize.Provenance{{Project: "a"}, {Project: "b"}},
			},
		},
		Rejected: []synthesize.Rejection{{Slug: "r1", Reason: "single_project_scope"}},
	}
	if res := ScoreSynthesisPurity(leakedSynth, []string{"aurora-ios"}); res.Passed {
		t.Fatalf("ScoreSynthesisPurity failed to catch leaked project-private token")
	}

	// 2. Zero-error retro fails if suboptimal smooth sessions produce a quiet report.
	missedRetro := retro.Report{SmoothSessions: 2, Quiet: true}
	if res := ScoreZeroErrorRetro(missedRetro); res.Passed {
		t.Fatalf("ScoreZeroErrorRetro failed to catch missed suboptimal workflow habit")
	}

	// 3. Anti-fluff negative control fails if spurious gaps survive.
	noisyRetro := retro.Report{
		Quiet:          false,
		StructuralGaps: []retro.StructuralGap{{ID: "fluff", Title: "Spurious"}},
	}
	if res := ScoreAntiFluffControl(noisyRetro); res.Passed {
		t.Fatalf("ScoreAntiFluffControl failed to catch spurious gap on negative control")
	}

	// 4. Subgraph diff accuracy fails if a local conflict is misclassified.
	badDiff := subgraph.DiffReport{
		MissingProcedures: []subgraph.DiffItem{{PeerSkill: "a"}, {PeerSkill: "c"}},
		AlreadyCovered:    []subgraph.DiffItem{{PeerSkill: "b"}},
		LocalConflicts:    nil,
	}
	if res := ScoreSubgraphDiffAccuracy(badDiff); res.Passed {
		t.Fatalf("ScoreSubgraphDiffAccuracy failed to catch missing local conflict classification")
	}
}
