package cli

import (
	"testing"
	"time"

	"github.com/johnwangggg/memory-collider/internal/trial"
)

func TestTreatmentOnlyDropsPreAdoptionBehavior(t *testing.T) {
	adopted := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	row := trial.Row{TS: adopted.Format(time.RFC3339)}
	before := adopted.Add(-48 * time.Hour)
	after := adopted.Add(2 * time.Hour)
	obs := []trial.VerdictObs{
		{Run: "r1", Verdict: "violated", ThreadEnd: before},
		{Run: "r2", Verdict: "compliant", ThreadEnd: after},
	}
	got := treatmentOnly(obs, row)
	if len(got) != 1 || got[0].Run != "r2" {
		t.Fatalf("pre-adoption verdict should be dropped, got %+v", got)
	}
}

func TestTreatmentOnlyUnknownTimeViolationsCannotConvict(t *testing.T) {
	// The production incident this encodes: pre-fix ledger rows carry no
	// thread times, and virtually all of them measured pre-adoption baseline
	// threads. Counting them rolled back four rules on fabricated evidence
	// within hours of adoption. Unknown-time violations are inadmissible.
	adopted := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	row := trial.Row{TS: adopted.Format(time.RFC3339)}
	obs := []trial.VerdictObs{{Run: "legacy", Verdict: "violated"}}
	got := treatmentOnly(obs, row)
	if len(got) != 0 {
		t.Fatalf("violation without any behavior time must not convict, got %+v", got)
	}
}

func TestTreatmentOnlyViolatedEndIsTheConvictingTime(t *testing.T) {
	adopted := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	row := trial.Row{TS: adopted.Format(time.RFC3339)}
	before := adopted.Add(-48 * time.Hour)
	after := adopted.Add(2 * time.Hour)
	// The violating thread predates adoption even though some other thread in
	// the batch is newer — the aggregate thread_end must not launder it.
	obs := []trial.VerdictObs{
		{Run: "r1", Verdict: "violated", ThreadEnd: after, ViolatedEnd: before},
		{Run: "r2", Verdict: "violated", ThreadEnd: after, ViolatedEnd: after},
	}
	got := treatmentOnly(obs, row)
	if len(got) != 1 || got[0].Run != "r2" {
		t.Fatalf("only the post-adoption violation may stand, got %+v", got)
	}
}

func TestTreatmentOnlyKeepsEverythingWhenRowUnparseable(t *testing.T) {
	obs := []trial.VerdictObs{{Run: "r1", Verdict: "violated", ThreadEnd: time.Now()}}
	got := treatmentOnly(obs, trial.Row{TS: "not-a-time"})
	if len(got) != 1 {
		t.Fatalf("unparseable adoption time must not destroy evidence")
	}
}
