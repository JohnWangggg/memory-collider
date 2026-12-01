package trial

import "time"

// Decision is what the evidence says to do with one probation rule.
type Decision string

const (
	Hold     Decision = "hold"
	Promote  Decision = "promote"
	Rollback Decision = "rollback"
)

// VerdictObs is one audit-ledger observation of a rule: which verdict, in
// which run, when. Runs matter because five threads in one audit are one
// observation of one week, not five independent weeks.
type VerdictObs struct {
	Run     string
	TS      time.Time
	Verdict string // audit.Compliant / audit.Violated / audit.Unobserved
	// ThreadEnd is the latest behavior timestamp behind the verdict. Zero when
	// the ledger row predates thread-time recording.
	ThreadEnd time.Time
	// ViolatedEnd is the latest behavior timestamp among the threads the
	// violation was seen in. Zero when unknown — and unknown means the
	// violation cannot convict, because pre- and post-adoption behavior are
	// indistinguishable without it.
	ViolatedEnd time.Time
}

// Thresholds — deliberately asymmetric, matching the adoption asymmetry.
// Violated evidence is expensive to fake (every quote is verified against the
// thread it cites), so one violation is enough to end a trial: the rule
// conflicted with a real workflow and probation did its job. Promotion is the
// opposite direction and must be slow: compliance in one lucky week proves
// nothing, so the bar is two independent runs at least seven days apart.
const (
	RollbackViolations = 1
	PromoteMinRuns     = 2
	PromoteMinSpan     = 7 * 24 * time.Hour
)

// Decide collapses one rule's verdict history into a lifecycle decision. The
// function is pure so the patrol integration can be tested without touching
// either ledger.
func Decide(obs []VerdictObs, now time.Time) (Decision, string) {
	violations, compliantRuns := 0, map[string]time.Time{}
	for _, o := range obs {
		switch o.Verdict {
		case "violated":
			violations++
		case "compliant":
			if _, ok := compliantRuns[o.Run]; !ok {
				compliantRuns[o.Run] = o.TS
			}
		}
	}
	if violations >= RollbackViolations {
		return Rollback, "violated with verbatim evidence; probation ends the trial"
	}
	if len(compliantRuns) >= PromoteMinRuns {
		var earliest, latest time.Time
		for _, ts := range compliantRuns {
			if earliest.IsZero() || ts.Before(earliest) {
				earliest = ts
			}
			if ts.After(latest) {
				latest = ts
			}
		}
		if latest.Sub(earliest) >= PromoteMinSpan {
			return Promote, "compliant across independent runs spanning a week"
		}
	}
	return Hold, ""
}
