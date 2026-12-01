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

func TestTreatmentOnlyKeepsRowsWithoutThreadTime(t *testing.T) {
	adopted := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	row := trial.Row{TS: adopted.Format(time.RFC3339)}
	obs := []trial.VerdictObs{{Run: "legacy", Verdict: "violated"}}
	got := treatmentOnly(obs, row)
	if len(got) != 1 {
		t.Fatalf("legacy rows without thread times must be kept, got %+v", got)
	}
}

func TestTreatmentOnlyKeepsEverythingWhenRowUnparseable(t *testing.T) {
	obs := []trial.VerdictObs{{Run: "r1", Verdict: "violated", ThreadEnd: time.Now()}}
	got := treatmentOnly(obs, trial.Row{TS: "not-a-time"})
	if len(got) != 1 {
		t.Fatalf("unparseable adoption time must not destroy evidence")
	}
}
