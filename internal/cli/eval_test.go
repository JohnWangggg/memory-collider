package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/golden"
)

// `collider eval` is the regression gate for the shipping pipeline: it must pass on a
// clean tree and fail loudly when the pipeline stops reproducing phase0.
func TestEvalMockPassesAllFiveRedlines(t *testing.T) {
	out, errOut, err := runCLI(t, "eval")
	if err != nil {
		t.Fatalf("eval: %v\n%s%s", err, out, errOut)
	}
	for _, needle := range []string{
		"positive_recall_rate      : 100.00%",
		"local_preservation_rate   : 100.00%",
		"Phase 0 Exit Gate: PASSED",
	} {
		if !strings.Contains(out, needle) {
			t.Fatalf("missing %q in:\n%s", needle, out)
		}
	}
}

func TestEvalJSONCarriesTheGateAndCounts(t *testing.T) {
	out, _, err := runCLI(t, "eval", "--json")
	if err != nil {
		t.Fatalf("eval --json: %v\n%s", err, out)
	}
	var report golden.Report
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("decode: %v\n%s", err, out)
	}
	if !report.GatePassed {
		t.Fatalf("gate = false: %v", report.Metrics)
	}
	if report.Counts["total"] != "50" || report.Counts["preservation"] != "10/10" {
		t.Fatalf("counts = %v", report.Counts)
	}
	if len(report.Results) != 50 {
		t.Fatalf("results = %d", len(report.Results))
	}
	// A failing positive case looks identical to a passing one in the counts; the
	// emitted label is the only thing that tells a type flip apart from a miss.
	labelled := 0
	for _, result := range report.Results {
		if result.Bucket == "positive" && result.Accepted > 0 && len(result.AcceptedDetails) == 0 {
			t.Fatalf("%s accepted %d collision(s) but reported no label", result.CaseID, result.Accepted)
		}
		if len(result.AcceptedDetails) > 0 {
			labelled++
		}
	}
	if labelled == 0 {
		t.Fatal("no case reported an accepted label")
	}
}

// A gate that exits 0 on a broken pipeline is worse than no gate: this asserts
// the exit status, not just the printed word.
func TestEvalExitsNonZeroWhenTheGateFails(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty_catalog.json")
	if err := os.WriteFile(empty, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := runCLI(t, "eval", "--catalog", empty, "--limit", "3")
	if err == nil {
		t.Fatalf("eval must fail with an empty catalog:\n%s%s", out, errOut)
	}
	if !strings.Contains(err.Error(), "golden gate failed") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if !strings.Contains(out, "Phase 0 Exit Gate: FAILED") {
		t.Fatalf("missing failure line:\n%s", out)
	}
}

func TestEvalBucketFilterNarrowsTheSet(t *testing.T) {
	out, _, err := runCLI(t, "eval", "--bucket", "preservation", "--json")
	if err != nil {
		t.Fatalf("eval: %v\n%s", err, out)
	}
	var report golden.Report
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if report.Counts["total"] != "10" {
		t.Fatalf("counts = %v", report.Counts)
	}
	if _, ok := report.Metrics["anti_fluff_silence_rate"]; !ok {
		t.Fatalf("metrics missing: %v", report.Metrics)
	}
	// An empty bucket scores 1.0 by phase0's convention, which must not read as
	// evidence that silence was proven.
	if report.Metrics["anti_fluff_silence_rate"] != 1 {
		t.Fatalf("silence rate = %v", report.Metrics["anti_fluff_silence_rate"])
	}
}

func TestEvalRejectsAnUnknownBucket(t *testing.T) {
	out, _, err := runCLI(t, "eval", "--bucket", "nope")
	if err == nil || !strings.Contains(err.Error(), `no case in bucket "nope"`) {
		t.Fatalf("err = %v\n%s", err, out)
	}
}

func TestEvalCaseSelectorNarrowsAndRejectsUnknownIDs(t *testing.T) {
	out, _, err := runCLI(t, "eval", "--case", "pos_01,pos_03")
	if err != nil {
		t.Fatalf("eval: %v\n%s", err, out)
	}
	if !strings.Contains(out, "positive:2/2") || !strings.Contains(out, "total:2") {
		t.Fatalf("selector did not narrow the set:\n%s", out)
	}
	_, _, err = runCLI(t, "eval", "--case", "pos_01,nope")
	if err == nil || !strings.Contains(err.Error(), "unknown case id") {
		t.Fatalf("unknown id accepted: %v", err)
	}
}
