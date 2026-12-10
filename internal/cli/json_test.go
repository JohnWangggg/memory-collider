package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/mem"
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
// jsonContractCase is one command's promise: these args must write exactly one
// JSON object carrying these top-level fields.
type jsonContractCase struct {
	name string
	args []string
	keys []string // top-level fields the document must carry
	// prepare runs after the shared fixture and returns args the case needs on top
	// of its own (a session path, a report, a repository). nil means the shared
	// fixture is enough.
	prepare func(t *testing.T, home string) []string
}

func jsonContractCases() []jsonContractCase {
	return []jsonContractCase{
		{"history", []string{"history", "--json"}, []string{"applied", "runs"}, nil},
		{"outcome", []string{"outcome", "--json"}, []string{"applied", "outcomes_file"}, nil},
		{"projects-list", []string{"projects", "list", "--json"}, []string{"projects", "total"}, nil},
		{"team-status", []string{"team", "status", "--json"}, []string{"pulled", "drift"}, nil},
		{"export", []string{"export", "--json"}, nil, nil},
		{"eval", []string{"eval", "--json", "--limit", "1"}, []string{"phase0_exit_gate_passed", "metrics"}, nil},
		{"mem-push", []string{"mem", "push", "--json"}, []string{"plans", "results"}, nil},
		{"apply", []string{"apply", "--json", "--yes"}, []string{"report", "outcomes"}, nil},
		{"status", []string{"status", "--json"}, []string{"skills"}, nil},
		{"sync", []string{"sync", "--json"}, []string{"upstreams"}, nil},
		{"patrol-dry", []string{"patrol", "--json", "--dry-run"}, []string{"dry_run"}, nil},
		{"projects-confirm", []string{"projects", "confirm", "--json", "/Users/dev/confirmed", "--privacy", "remote"}, []string{"project", "privacy"}, nil},
		{"doctor", []string{"doctor", "--json"}, []string{"home", "checks", "summary"}, nil},
		{"adopt", []string{"adopt", "--json"}, []string{"skill", "canonical"}, prepareAdoptCase},
		{"collide", []string{"collide", "--json"}, []string{"threads_screened", "clusters"}, prepareCollideCase},
		{"audit", []string{"audit", "--json"}, []string{"judge", "rules"}, prepareAuditCase},
		{"contribute", []string{"contribute", "--json"}, []string{"report", "contributions"}, prepareContributeCase},
		{"team-pull", []string{"team", "pull", "--json"}, []string{"manifest", "added"}, prepareTeamPullCase},
		{"synthesize", []string{"synthesize", "--json"}, []string{"space_id", "global_candidates", "rejected"}, prepareSynthesizeCase},
		{"retro", []string{"retro", "--json"}, []string{"mode", "quiet", "structural_gaps"}, prepareRetroCase},
		{"subgraph-export", []string{"subgraph", "export", "--json"}, []string{"out_dir", "procedures", "files_written"}, prepareSubgraphExportCase},
		{"subgraph-diff", []string{"subgraph", "diff", "--json"}, []string{"bundle_dir", "missing_procedures", "already_covered", "local_conflicts"}, prepareSubgraphDiffCase},
	}
}

func TestEveryJSONCommandEmitsOneParseableDocument(t *testing.T) {
	for _, tc := range jsonContractCases() {
		t.Run(tc.name, func(t *testing.T) {
			home := setupHome(t)
			writeSkill(t, home, "systematic-debugging")
			writeSeedReport(t, home)

			args := tc.args
			if tc.prepare != nil {
				args = append(args, tc.prepare(t, home)...)
			}

			out, errOut, err := runCLI(t, args...)
			if strings.TrimSpace(out) == "" {
				t.Fatalf("%v wrote nothing to stdout (err=%v stderr=%q): a --json command that "+
					"cannot report still owes its consumer a document", args, err, errOut)
			}
			if !json.Valid([]byte(out)) {
				t.Fatalf("%v did not emit a JSON document: %q (stderr %q)", args, out, errOut)
			}
			var body map[string]any
			if err := json.Unmarshal([]byte(out), &body); err != nil {
				t.Fatalf("%v emitted %T, want an object: %v", args, body, err)
			}
			for _, key := range tc.keys {
				if _, ok := body[key]; !ok {
					t.Fatalf("%v document has no %q: %s", args, key, out)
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

// The case list is hand-written so a new command cannot be silently "covered" by
// reflection. This is the other half of that decision: reflection enumerates every
// command that really registers --json and fails when one has no case. Without it
// the list rots the day someone adds the flag — which is the failure the
// hand-written list exists to prevent.
func TestEveryCommandWithAJSONFlagHasAContractCase(t *testing.T) {
	covered := map[string]bool{}
	for _, tc := range jsonContractCases() {
		covered[strings.Join(commandWords(tc.args), " ")] = true
	}
	var missing []string
	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		if cmd.Flags().Lookup("json") != nil {
			path := strings.TrimPrefix(cmd.CommandPath(), "collider ")
			if !covered[path] {
				missing = append(missing, cmd.CommandPath())
			}
		}
		for _, child := range cmd.Commands() {
			walk(child)
		}
	}
	walk(NewRootCmd())
	if len(missing) != 0 {
		t.Fatalf("commands that register --json without a contract case: %s", strings.Join(missing, ", "))
	}
}

// commandWords takes the command path out of a case's args: everything before the
// first flag.
func commandWords(args []string) []string {
	var words []string
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			break
		}
		words = append(words, arg)
	}
	return words
}

// The prepare hooks below build only what a case needs on top of the shared
// fixture. Each one reuses the stubs its own command's tests already trust, so a
// contract case and a behaviour test can never disagree about what "a run" is.

func prepareAdoptCase(t *testing.T, home string) []string {
	t.Helper()
	writeSkill(t, filepath.Join(home, "staging"), "adopted-skill")
	return []string{filepath.Join(home, "staging", "adopted-skill", "SKILL.md")}
}

func prepareCollideCase(t *testing.T, home string) []string {
	t.Helper()
	writeSkill(t, filepath.Join(home, "cache", "bases", "fixture"), "systematic-debugging")
	session := writeFrictionSession(t, home)
	pointGateways(t, home, contractGateway(t))
	return []string{"--session", session}
}

func prepareAuditCase(t *testing.T, home string) []string {
	t.Helper()
	pointClaudeLogs(t, home)
	writeSkill(t, filepath.Join(home, "cache", "bases", "fixture"), "systematic-debugging")
	base, _, _ := stubJudge(t, "别猜了，先看日志")
	pointGateways(t, home, base)
	return nil
}

func prepareContributeCase(t *testing.T, home string) []string {
	t.Helper()
	writeSkill(t, home, "systematic-debugging")
	body := canonicalBody("systematic-debugging")
	patched := strings.Replace(body, "- Reproduce the failure.", "- Reproduce the failure.\n- Read the first error.", 1)
	report := writeReport(t, home, collide.Accepted{
		Candidate: collide.Candidate{SkillName: "systematic-debugging", CollisionType: "missing_guardrail", Confidence: 0.9},
		Path:      filepath.Join(home, "canonical", "global", "systematic-debugging", "SKILL.md"),
		BaseHash:  hashText(body),
		Patched:   patched,
		Diff:      "--- a/SKILL.md\n+++ b/SKILL.md\n@@\n-- Reproduce the failure.\n+- Reproduce the failure.\n+- Read the first error.\n",
	})
	return []string{report}
}

func prepareTeamPullCase(t *testing.T, _ string) []string {
	t.Helper()
	repo := teamRepo(t, "version: \"1\"\nname: org\nupstreams:\n  - name: anthropic-skills\n    type: git\n    url: https://github.com/anthropics/skills.git\n")
	return []string{"--repo", repo}
}

func prepareSynthesizeCase(t *testing.T, home string) []string {
	t.Helper()
	snap := mem.GraphSnapshot{
		SpaceID: "default",
		Communities: []mem.Community{
			{ID: "c1", Name: "proj-a", Summary: "Atomic file writes"},
			{ID: "c2", Name: "proj-b", Summary: "Atomic file writes"},
		},
		Crystals: []mem.Crystal{
			{ID: "cr1", Title: "Atomic writes", SpaceID: "default", Body: "Stage writes with temp file + rename."},
		},
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	inputPath := filepath.Join(home, "synth-contract.json")
	if err := os.WriteFile(inputPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	srv := mockSynthesizeLLMServer(t, `{"candidates":[]}`)
	t.Cleanup(srv.Close)
	pointGateways(t, home, srv.URL)
	return []string{"--input", inputPath}
}

func prepareRetroCase(t *testing.T, home string) []string {
	t.Helper()
	snap := mem.GraphSnapshot{
		SpaceID:     "default",
		Communities: []mem.Community{{ID: "c1", Name: "backend", Summary: "Fast code-first shipping"}},
	}
	rawSnap, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	graphPath := filepath.Join(home, "retro-graph.json")
	if err := os.WriteFile(graphPath, rawSnap, 0o600); err != nil {
		t.Fatal(err)
	}
	bmPath := filepath.Join(home, "tdd.md")
	if err := os.WriteFile(bmPath, []byte("---\nname: tdd\ndescription: test first\n---\nWrite a failing test first.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := mockSynthesizeLLMServer(t, `{"structural_gaps":[],"mature_principles":[],"structural_escalations":[],"stale_rules":[],"follow_up_actions":[]}`)
	t.Cleanup(srv.Close)
	pointGateways(t, home, srv.URL)
	return []string{"--full", "--graph", graphPath, "--benchmark", bmPath}
}

func prepareSubgraphExportCase(t *testing.T, home string) []string {
	t.Helper()
	snap := mem.GraphSnapshot{
		SpaceID: "default",
		Crystals: []mem.Crystal{
			{ID: "cr1", Title: "Atomic Writes", SpaceID: "default", UnitType: "procedure", Body: "Stage writes with temp file + rename."},
		},
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	graphPath := filepath.Join(home, "subgraph-in.json")
	if err := os.WriteFile(graphPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return []string{"--graph", graphPath, "--out", filepath.Join(home, "subgraph-out")}
}

func prepareSubgraphDiffCase(t *testing.T, home string) []string {
	t.Helper()
	bundleDir := filepath.Join(home, "peer-bundle")
	if err := os.MkdirAll(filepath.Join(bundleDir, "procedures"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "index.md"), []byte("---\nname: peer\ntype: index\n---\n# Peer\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "procedures", "tdd.md"), []byte("---\nname: tdd\ntype: procedure\nstatus: active\ndescription: Test first\n---\nWrite a failing test first.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return []string{bundleDir}
}

// contractGateway answers Stage 1 with one cluster and Stage 2 with an empty
// collision list: a whole collide run with no network and no cost.
func contractGateway(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var reply string
		if strings.Contains(string(body), "threads") {
			reply = string(mustJSON(t, map[string]any{"clusters": []any{map[string]any{
				"cluster_id":        "fc_001",
				"friction_category": "tool_error_loop",
				"summary":           "debugging loop",
				"skill_hint":        "systematic-debugging",
				"evidences": []any{map[string]any{
					"thread_id": "cc-1", "verbatim_quote": "别猜了，先看日志", "message_range": []int{3, 3},
				}},
			}}}))
		} else {
			reply = string(mustJSON(t, map[string]any{"collisions": []any{}}))
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, string(mustJSON(t, map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": reply}}},
		})))
	}))
	t.Cleanup(server.Close)
	return server.URL + "/v1"
}
