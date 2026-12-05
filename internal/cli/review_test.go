package cli

import (
	"os"
	"path/filepath"
	"strings"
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

// The native window and the apply pipeline meet at one contract: review items
// go in, decisions come back, and only then may files or review ledgers move.
// This fixture drives the real `apply --gui` command path with that contract
// scripted; internal/appui/review_test.go separately clicks the real widgets.
func TestApplyGUIReviewDecisionsDriveWrites(t *testing.T) {
	home := setupHome(t)
	firstDest := filepath.Join(home, "canonical", "global", "systematic-debugging", "SKILL.md")
	secondDest := filepath.Join(home, "canonical", "global", "second-skill", "SKILL.md")
	for _, dest := range []string{firstDest, secondDest} {
		if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	firstBase := localSkill
	secondBase := strings.Replace(localSkill, "name: systematic-debugging", "name: second-skill", 1)
	if err := os.WriteFile(firstDest, []byte(firstBase), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secondDest, []byte(secondBase), 0o600); err != nil {
		t.Fatal(err)
	}
	firstPatched := strings.Replace(firstBase, "- Reproduce the failure.", "- Reproduce the failure.\n- Read the error verbatim.", 1)
	secondPatched := strings.Replace(secondBase, "- Reproduce the failure.", "- Reproduce the failure.\n- Must not land.", 1)
	report := writeReport(t, home,
		collide.Accepted{ID: "col_001", Candidate: collide.Candidate{SkillName: "systematic-debugging", CollisionType: "missing_guardrail", Confidence: 0.9}, Path: firstDest, BaseHash: hashText(firstBase), Patched: firstPatched},
		collide.Accepted{ID: "col_002", Candidate: collide.Candidate{SkillName: "second-skill", CollisionType: "missing_guardrail", Confidence: 0.9}, Path: secondDest, BaseHash: hashText(secondBase), Patched: secondPatched},
	)

	oldReviewer := guiReviewer
	defer func() { guiReviewer = oldReviewer }()
	guiReviewer = func(items []tui.Item, gotHome string) (tui.Outcome, error) {
		if gotHome != home || len(items) != 2 {
			t.Fatalf("review input mismatch: home=%q items=%d", gotHome, len(items))
		}
		return tui.Outcome{Results: []tui.Result{
			{ID: "col_001", Decision: tui.Accept, Patched: firstPatched, MemEnabled: true},
			{ID: "col_002", Decision: tui.Skip, Patched: secondPatched, MemEnabled: true},
		}}, nil
	}

	out, errOut, err := runCLI(t, "apply", "--report", report, "--gui")
	if err != nil {
		t.Fatalf("apply --gui: %v\n%s\n%s", err, out, errOut)
	}
	written, err := os.ReadFile(firstDest)
	if err != nil || !strings.Contains(string(written), "Read the error verbatim") {
		t.Fatalf("accepted item not written: %v\n%s", err, written)
	}
	skipped, err := os.ReadFile(secondDest)
	if err != nil || string(skipped) != secondBase {
		t.Fatalf("skipped item changed: %v\n%s", err, skipped)
	}
	reviewLedger, err := os.ReadFile(filepath.Join(home, "state", "review.jsonl"))
	if err != nil || !strings.Contains(string(reviewLedger), `"skill":"second-skill"`) || !strings.Contains(string(reviewLedger), `"action":"skipped"`) {
		t.Fatalf("skip was not recorded in the review ledger: %v\n%s", err, reviewLedger)
	}

	beforeDiscard, _ := os.ReadFile(firstDest)
	guiReviewer = func(items []tui.Item, gotHome string) (tui.Outcome, error) {
		return tui.Outcome{Discarded: true}, nil
	}
	out, errOut, err = runCLI(t, "apply", "--report", report, "--gui")
	if err != nil || !strings.Contains(out, "review discarded") {
		t.Fatalf("discard path: err=%v out=%s errOut=%s", err, out, errOut)
	}
	afterDiscard, _ := os.ReadFile(firstDest)
	if string(afterDiscard) != string(beforeDiscard) {
		t.Fatalf("discard wrote a target file")
	}
	ledgerAfter, _ := os.ReadFile(filepath.Join(home, "state", "review.jsonl"))
	if string(ledgerAfter) != string(reviewLedger) {
		t.Fatalf("discard recorded extra review decisions:\n%s", ledgerAfter)
	}
}
