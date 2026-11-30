package cli

import (
	"testing"

	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/tui"
)

// A row the reviewer never reached must not become a decision. Recording it as
// "skipped" mutes the collision for the whole cooldown on a run where nobody read
// it — the loudest way for a review screen to lose a finding.
func TestPendingItemsAreNotRecordedAsDecisions(t *testing.T) {
	outcome := reviewOutcome{choices: map[string]reviewChoice{}}
	recordResults(&outcome, []tui.Result{
		{ID: "col_001", Decision: tui.Accept, Patched: "patched body", MemEnabled: true},
		{ID: "col_002", Decision: tui.Pending},
	})

	if got := outcome.choice(collide.Accepted{ID: "col_001"}).state; got != reviewAcceptState {
		t.Fatalf("col_001 = %q, want accepted", got)
	}
	choice := outcome.choice(collide.Accepted{ID: "col_002"})
	if choice.state != reviewPendingState {
		t.Fatalf("col_002 = %q, want pending", choice.state)
	}
	if choice.reason != "" {
		t.Fatalf("a pending item must not carry a ledger reason, got %q", choice.reason)
	}
}

// The reviewer types a reason for their own future self; overwriting it with a
// generic string throws away the only part of the entry that explains the decision.
func TestIgnoreReasonAndScopeSurviveTheMapping(t *testing.T) {
	outcome := reviewOutcome{choices: map[string]reviewChoice{}}
	recordResults(&outcome, []tui.Result{{
		ID: "col_001", Decision: tui.Ignore, MemEnabled: true,
		Scope: "project", Project: "/work/alpha", Until: "upstream_change",
		Reason: "team style lives in CLAUDE.md",
	}})

	choice := outcome.choice(collide.Accepted{ID: "col_001"})
	if choice.state != reviewIgnoreState {
		t.Fatalf("state = %q, want ignored", choice.state)
	}
	if choice.reason != "team style lives in CLAUDE.md" {
		t.Fatalf("reason = %q, want the reviewer's own words", choice.reason)
	}
	if choice.scope != "project" || choice.project != "/work/alpha" || choice.until != "upstream_change" {
		t.Fatalf("scope lost: %+v", choice)
	}
}

func TestIgnoreWithoutAReasonFallsBackToTheGenericOne(t *testing.T) {
	outcome := reviewOutcome{choices: map[string]reviewChoice{}}
	recordResults(&outcome, []tui.Result{{ID: "col_001", Decision: tui.Ignore}})
	if got := outcome.choice(collide.Accepted{ID: "col_001"}).reason; got != "ignored in review" {
		t.Fatalf("reason = %q", got)
	}
}

func TestSkipRecordsACoolingReason(t *testing.T) {
	outcome := reviewOutcome{choices: map[string]reviewChoice{}}
	recordResults(&outcome, []tui.Result{{ID: "col_001", Decision: tui.Skip}})
	choice := outcome.choice(collide.Accepted{ID: "col_001"})
	if choice.state != reviewSkipState || choice.reason != "skipped in review; cooling down" {
		t.Fatalf("choice = %+v", choice)
	}
}

// `[m] mem: off` has to reach the proposal list, or the key promises something it
// does not do while the write still happens.
func TestMemOffDropsTheNowledgeMemProposal(t *testing.T) {
	outcome := reviewOutcome{choices: map[string]reviewChoice{}}
	recordResults(&outcome, []tui.Result{
		{ID: "col_001", Decision: tui.Accept, MemEnabled: true},
		{ID: "col_002", Decision: tui.Accept, MemEnabled: false},
	})
	applied := []collide.Accepted{
		{ID: "col_001", Candidate: collide.Candidate{SkillName: "my-debug"}},
		{ID: "col_002", Candidate: collide.Candidate{SkillName: "my-debug"}},
	}

	kept := memEligible(applied, outcome)
	if len(kept) != 1 || kept[0].ID != "col_001" {
		t.Fatalf("kept = %+v, want only the item whose mem switch is on", kept)
	}
}

// Nothing in the map means the caller never reviewed (non-interactive, --yes), and
// the default is to propose: a silent absence must not turn the write off.
func TestAnUnreviewedItemStillProposes(t *testing.T) {
	kept := memEligible([]collide.Accepted{{ID: "col_001"}}, reviewOutcome{choices: map[string]reviewChoice{}})
	if len(kept) != 1 {
		t.Fatalf("kept = %d, want the item kept by default", len(kept))
	}
}
