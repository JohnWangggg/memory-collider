package trial

import (
	"testing"
	"time"
)

func at(day int) time.Time { return time.Date(2026, 12, day, 12, 0, 0, 0, time.UTC) }

func TestDecideRollsBackOnOneViolation(t *testing.T) {
	d, _ := Decide([]VerdictObs{{Run: "r1", TS: at(1), Verdict: "violated"}}, at(2))
	if d != Rollback {
		t.Fatalf("one violation must end the trial, got %q", d)
	}
}

func TestDecideHoldsOnOneCompliantRun(t *testing.T) {
	d, _ := Decide([]VerdictObs{{Run: "r1", TS: at(1), Verdict: "compliant"}}, at(2))
	if d != Hold {
		t.Fatalf("one lucky week proves nothing, got %q", d)
	}
}

func TestDecidePromotesAcrossTwoRunsSevenDays(t *testing.T) {
	d, _ := Decide([]VerdictObs{
		{Run: "r1", TS: at(1), Verdict: "compliant"},
		{Run: "r1", TS: at(1), Verdict: "unobserved"},
		{Run: "r2", TS: at(9), Verdict: "compliant"},
	}, at(10))
	if d != Promote {
		t.Fatalf("two independent compliant runs spanning a week must promote, got %q", d)
	}
}

func TestDecideHoldsWhenRunsTooClose(t *testing.T) {
	d, _ := Decide([]VerdictObs{
		{Run: "r1", TS: at(1), Verdict: "compliant"},
		{Run: "r2", TS: at(3), Verdict: "compliant"},
	}, at(4))
	if d != Hold {
		t.Fatalf("runs two days apart are one observation of one week, got %q", d)
	}
}

func TestDecideHoldsOnUnobservedOnly(t *testing.T) {
	d, _ := Decide([]VerdictObs{
		{Run: "r1", TS: at(1), Verdict: "unobserved"},
		{Run: "r2", TS: at(10), Verdict: "unobserved"},
	}, at(11))
	if d != Hold {
		t.Fatalf("absence of evidence is not evidence of compliance, got %q", d)
	}
}
