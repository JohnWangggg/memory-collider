package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/collide"
)

// Every command that offers --json must put exactly one JSON document on stdout —
// nothing else, on every run, including the empty and the failing ones. Two
// production failures motivate this test: `collider patrol --json` printed its sync
// progress into the document, and `collider mem push --json` printed a sentence instead
// of a document when there was nothing to push, so a parser saw prose on exactly
// the runs it was written for.
//
// The commands are listed rather than discovered: reflection over cobra would pass
// silently the day a new command forgets the flag.
func TestEveryJSONCommandEmitsOneParseableDocument(t *testing.T) {
	cases := []struct {
		name string
		args []string
		keys []string // top-level fields the document must carry
	}{
		{"history", []string{"history", "--json"}, []string{"applied", "runs"}},
		{"outcome", []string{"outcome", "--json"}, []string{"applied", "outcomes_file"}},
		{"projects-list", []string{"projects", "list", "--json"}, []string{"projects", "total"}},
		{"team-status", []string{"team", "status", "--json"}, []string{"pulled", "drift"}},
		{"export", []string{"export", "--json"}, nil},
		{"eval", []string{"eval", "--json", "--limit", "1"}, []string{"phase0_exit_gate_passed", "metrics"}},
		{"mem-push", []string{"mem", "push", "--json"}, []string{"plans", "results"}},
		{"apply", []string{"apply", "--json", "--yes"}, []string{"report", "outcomes"}},
		{"status", []string{"status", "--json"}, []string{"skills"}},
		{"sync", []string{"sync", "--json"}, []string{"upstreams"}},
		{"patrol-dry", []string{"patrol", "--json", "--dry-run"}, []string{"dry_run"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := setupHome(t)
			writeSkill(t, home, "systematic-debugging")
			writeSeedReport(t, home)

			out, errOut, err := runCLI(t, tc.args...)
			if strings.TrimSpace(out) == "" {
				t.Fatalf("%v wrote nothing to stdout (err=%v stderr=%q): a --json command that "+
					"cannot report still owes its consumer a document", tc.args, err, errOut)
			}
			if !json.Valid([]byte(out)) {
				t.Fatalf("%v did not emit a JSON document: %q (stderr %q)", tc.args, out, errOut)
			}
			var body map[string]any
			if err := json.Unmarshal([]byte(out), &body); err != nil {
				t.Fatalf("%v emitted %T, want an object: %v", tc.args, body, err)
			}
			for _, key := range tc.keys {
				if _, ok := body[key]; !ok {
					t.Fatalf("%v document has no %q: %s", tc.args, key, out)
				}
			}
		})
	}
}

// A filter that selects nothing is still a run: the JSON consumer gets an empty
// outcome list and a non-zero exit, not a sentence about it.
func TestApplyJSONCarriesAnEmptyOutcomeList(t *testing.T) {
	home := setupHome(t)
	writeSecondSkill(t, home, "systematic-debugging")
	path := writeSeedReport(t, home)

	out, _, err := runCLI(t, "apply", "--report", path, "--json", "--filter", "severity=high")
	if err == nil {
		t.Fatal("a filter that matches nothing must exit non-zero")
	}
	if strings.TrimSpace(out) == "" {
		t.Fatal("--json must document the empty run instead of printing prose")
	}
	var body struct {
		Outcomes []applyOutcome `json:"outcomes"`
	}
	if err := json.Unmarshal([]byte(out), &body); err != nil {
		t.Fatalf("stdout is not the apply document: %v (%q)", err, out)
	}
	if body.Outcomes == nil {
		t.Fatalf("outcomes must be [] rather than null: %q", out)
	}
	if len(body.Outcomes) != 0 {
		t.Fatalf("outcomes = %+v", body.Outcomes)
	}
}

// writeSeedReport leaves one applyable collision in `home`, so commands that need a
// report have one without each case building its own.
func writeSeedReport(t *testing.T, home string) string {
	t.Helper()
	body := canonicalBody("systematic-debugging")
	patched := strings.Replace(body, "- Reproduce the failure.", "- Reproduce the failure.\n- Read the first error.", 1)
	return writeReport(t, home, collide.Accepted{
		Candidate: collide.Candidate{SkillName: "systematic-debugging", CollisionType: "missing_guardrail", Confidence: 0.9},
		Path:      filepath.Join(home, "canonical", "global", "systematic-debugging", "SKILL.md"),
		BaseHash:  hashText(body),
		Patched:   patched,
	})
}
