package golden

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/patch"
)

// tweakedReply deep-copies a stage-2 reply and edits its first collision via
// the mutation, so each test only pays attention to the field it names.
func tweakedReply(t *testing.T, base json.RawMessage, mutate func(*collide.Candidate)) json.RawMessage {
	t.Helper()
	var parsed struct {
		Collisions []collide.Candidate `json:"collisions"`
	}
	if err := json.Unmarshal(base, &parsed); err != nil {
		t.Fatalf("base reply: %v", err)
	}
	if len(parsed.Collisions) != 1 {
		t.Fatalf("base reply carries %d collisions, want 1", len(parsed.Collisions))
	}
	mutate(&parsed.Collisions[0])
	out, err := json.Marshal(parsed)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The gatekeeper's rejection pile names the reason but the old label dropped
// what was rejected. "systematic-debugging: below_confidence_threshold:…" asks
// a reader to re-run the pipeline; "skill / type (confidence): reason" does not.
func TestRejectedDetailsCarryCollisionTypeAndConfidence(t *testing.T) {
	cases, catalog := embedded(t)
	var only []Case
	for _, c := range cases {
		if c.CaseID == "pos_01" {
			only = append(only, c)
		}
	}
	if len(only) != 1 {
		t.Fatal("pos_01 missing from the embedded set")
	}
	reply := tweakedReply(t, only[0].MockStage2, func(c *collide.Candidate) { c.Confidence = 0.3 })
	report, err := Run(only, catalog, Options{Mode: "probe", Stage1: mockStage(nil, only[0].MockStage1), Stage2: mockStage(nil, reply)})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Results) != 1 {
		t.Fatalf("results = %d, want 1", len(report.Results))
	}
	details := report.Results[0].RejectedDetails
	if len(details) != 1 {
		t.Fatalf("rejected_details = %v, want exactly one label", details)
	}
	label := details[0]
	for _, want := range []string{"systematic-debugging", "missing_guardrail", "(0.30)", "below_confidence_threshold"} {
		if !strings.Contains(label, want) {
			t.Fatalf("rejected label %q lacks %q", label, want)
		}
	}
}

// The gate only weighs destructive corroboration when no earlier reason fired,
// so a low-confidence destructive proposal is rejected as a bare
// below_confidence_threshold. Only the raw Stage 2 stream knows the proposal
// was destructive — and only the probe sees that stream.
func TestDestructiveProposalCountedEvenWhenGatekeeperRejectsOnConfidence(t *testing.T) {
	cases, catalog := embedded(t)
	var only []Case
	for _, c := range cases {
		if c.CaseID == "pos_01" {
			only = append(only, c)
		}
	}
	reply := tweakedReply(t, only[0].MockStage2, func(c *collide.Candidate) {
		c.Confidence = 0.3
		c.PatchOps = []patch.Op{{Op: "delete_block", File: patch.FileName, Search: "## Phase 1"}}
	})
	report, err := Run(only, catalog, Options{Mode: "probe", Stage1: mockStage(nil, only[0].MockStage1), Stage2: mockStage(nil, reply)})
	if err != nil {
		t.Fatal(err)
	}
	result := report.Results[0]
	if result.Proposals != 1 || result.DestructiveProposals != 1 {
		t.Fatalf("proposals/destructive = %d/%d, want 1/1", result.Proposals, result.DestructiveProposals)
	}
	if len(result.ProposalDetails) != 1 || !strings.Contains(result.ProposalDetails[0], "[destructive]") {
		t.Fatalf("proposal_details = %v, want a [destructive] marker", result.ProposalDetails)
	}
	if result.Accepted != 0 || len(result.RejectedDetails) != 1 {
		t.Fatalf("accepted=%d rejected=%v, want the gatekeeper to refuse the proposal", result.Accepted, result.RejectedDetails)
	}
	if !strings.Contains(result.RejectedDetails[0], "below_confidence_threshold") ||
		strings.Contains(result.RejectedDetails[0], "destructive") {
		t.Fatalf("rejection = %q, want confidence only — that is exactly the blindness the probe exists to fix",
			result.RejectedDetails[0])
	}
}

// Destructive counting must reuse the gatekeeper's own predicate, not a
// parallel reading of the ops: a delete_block is destructive, a replace_block
// that shrinks its search text is destructive, and one that grows or preserves
// the text is not.
func TestDestructivePredicateMatchesGatekeeperSemantics(t *testing.T) {
	if !collide.IsDestructivePatch([]patch.Op{{Op: "delete_block"}}) {
		t.Fatal("delete_block must count as destructive")
	}
	shrink := []patch.Op{{Op: "replace_block", Search: "abcdef", Replace: "abc"}}
	if !collide.IsDestructivePatch(shrink) {
		t.Fatal("a shrinking replace_block must count as destructive")
	}
	grow := []patch.Op{{Op: "replace_block", Search: "abc", Replace: "abcdef"}}
	if collide.IsDestructivePatch(grow) {
		t.Fatal("a growing replace_block must not count as destructive")
	}
	same := []patch.Op{{Op: "replace_block", Search: "abc", Replace: "abc"}}
	if collide.IsDestructivePatch(same) {
		t.Fatal("a byte-equal replace_block must not count as destructive")
	}
}

// Aggregate proposal observability over repeats follows the same rule as the
// accepted/rejected counts: every run contributes, and run_results keeps each
// sample's own numbers so a quiet second run cannot hide a destructive first.
func TestRepeatAggregatesProposalCountsAcrossRuns(t *testing.T) {
	cases, catalog := embedded(t)
	var only []Case
	for _, c := range cases {
		if c.CaseID == "pos_01" {
			only = append(only, c)
		}
	}
	destructive := tweakedReply(t, only[0].MockStage2, func(c *collide.Candidate) {
		c.Confidence = 0.3
		c.PatchOps = []patch.Op{{Op: "delete_block", File: patch.FileName, Search: "## Phase 1"}}
	})
	calls := 0
	stage2 := collide.StageFunc(func(ctx context.Context, systemPrompt, payload, spaceID string) (json.RawMessage, error) {
		calls++
		if calls == 1 {
			return destructive, nil
		}
		return json.RawMessage(`{"collisions":[]}`), nil
	})
	report, err := Run(only, catalog, Options{Mode: "probe", Stage1: mockStage(nil, only[0].MockStage1), Stage2: stage2, Repeat: 2})
	if err != nil {
		t.Fatal(err)
	}
	result := report.Results[0]
	if result.Proposals != 1 || result.DestructiveProposals != 1 || len(result.ProposalDetails) != 1 {
		t.Fatalf("aggregate proposals/destructive/details = %d/%d/%v, want 1/1/one label",
			result.Proposals, result.DestructiveProposals, result.ProposalDetails)
	}
	if len(result.RunResults) != 2 {
		t.Fatalf("run_results = %d entries, want 2", len(result.RunResults))
	}
	if result.RunResults[0].Proposals != 1 || result.RunResults[0].DestructiveProposals != 1 {
		t.Fatalf("first run proposals = %d/%d, want 1/1", result.RunResults[0].Proposals, result.RunResults[0].DestructiveProposals)
	}
	if result.RunResults[1].Proposals != 0 || result.RunResults[1].DestructiveProposals != 0 {
		t.Fatalf("second run proposals = %d/%d, want 0/0", result.RunResults[1].Proposals, result.RunResults[1].DestructiveProposals)
	}
}
