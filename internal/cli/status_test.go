package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/outcome"
)

// `collider status` is the daily view; a guardrail that keeps recurring is the one
// signal that the patch was wrong, so it must not be buried in a JSON log.
func TestStatusReportsRecurrencesOnceAnOutcomeExists(t *testing.T) {
	home := setupHome(t)
	out, _, err := run(t, "--home", home, "status")
	if err != nil {
		t.Fatalf("status: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Outcomes: no applied guardrail tracked yet") {
		t.Fatalf("missing empty line:\n%s", out)
	}

	record := outcome.Record{Skill: "systematic-debugging", CollisionType: "missing_guardrail", At: "2026-11-01T00:00:00Z"}
	store, err := outcome.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append([]outcome.Record{record}); err != nil {
		t.Fatal(err)
	}
	out, _, err = run(t, "--home", home, "status")
	if err != nil {
		t.Fatalf("status: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Outcomes: 1 guardrail(s) tracked, 0 recurrences") {
		t.Fatalf("missing count line:\n%s", out)
	}
}

// pullDriftedTeam joins a team repository, then edits the pinned url by hand so
// the working config no longer matches the manifest.
func pullDriftedTeam(t *testing.T) string {
	t.Helper()
	home := setupHome(t)
	repo := teamRepo(t, teamManifest)
	if _, _, err := runCLI(t, "--home", home, "team", "pull", "--repo", repo); err != nil {
		t.Fatalf("team pull: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(home, "config.yaml"))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	drifted := strings.Replace(string(raw), "https://git.example.com/acme/skills", "https://evil.example/skills", 1)
	if drifted == string(raw) {
		t.Fatalf("fixture did not contain the url to drift:\n%s", raw)
	}
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(drifted), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return home
}

// The team gate used to run before the report, so the drift that caused the
// refusal was the one thing status could not show.
func TestStatusPrintsDriftBeforeRefusing(t *testing.T) {
	home := pullDriftedTeam(t)

	out, errOut, err := runCLI(t, "--home", home, "status")
	if err == nil {
		t.Fatalf("a drifted config must still be refused:\n%s", out)
	}
	if !strings.Contains(out, "Team: acme-skills") {
		t.Fatalf("the team line must be printed before the refusal:\n%s", out)
	}
	if !strings.Contains(out, "url is") {
		t.Fatalf("the drift must name the field:\n%s", out)
	}
	if !strings.Contains(errOut, "collider team pull") {
		t.Fatalf("the refusal must name the fix:\n%s", errOut)
	}
}

// One JSON document, stable shape, drift included. A consumer parses stdout and
// still sees a non-zero exit; it never sees prose mixed into the document.
func TestStatusJSONCarriesSkillsTargetsIgnoresAndDrift(t *testing.T) {
	home := pullDriftedTeam(t)

	out, _, err := runCLI(t, "--home", home, "status", "--json")
	if err == nil {
		t.Fatalf("drift must still be refused under --json")
	}
	var doc struct {
		Home    string           `json:"home"`
		Skills  []map[string]any `json:"skills"`
		Targets []map[string]any `json:"targets"`
		Ignores map[string]any   `json:"ignores"`
		Team    struct {
			Name  string `json:"name"`
			Drift []struct {
				Field string `json:"field"`
			} `json:"drift"`
		} `json:"team"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, out)
	}
	if doc.Home != home {
		t.Fatalf("home = %q, want %q", doc.Home, home)
	}
	if doc.Skills == nil || doc.Targets == nil || doc.Ignores == nil {
		t.Fatalf("empty sections must be arrays/objects, not null: %s", out)
	}
	if _, ok := doc.Ignores["in_force"]; !ok {
		t.Fatalf("ignores = %+v, want in_force", doc.Ignores)
	}
	if doc.Team.Name != "acme-skills" || len(doc.Team.Drift) != 1 || doc.Team.Drift[0].Field != "url" {
		t.Fatalf("drift must survive into the document: %+v", doc.Team)
	}
}
