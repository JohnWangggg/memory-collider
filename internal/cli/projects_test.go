package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/projects"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

func TestProjectsConfirmAndListPersistTheDecision(t *testing.T) {
	home := setupHome(t)
	if _, errOut, err := runCLI(t, "projects", "confirm", "/Users/dev/client-work", "--privacy", "local", "--note", "contract work"); err != nil {
		t.Fatalf("confirm: %v (%s)", err, errOut)
	}
	out, _, err := runCLI(t, "projects", "list")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if !strings.Contains(out, "/Users/dev/client-work") || !strings.Contains(out, "local") {
		t.Fatalf("the confirmed project must be listed:\n%s", out)
	}
	registry, err := projects.Load(home)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if verdict := registry.Decide("/Users/dev/client-work"); verdict.Privacy != projects.Local {
		t.Fatalf("the level must be on disk, not only in the table: %+v", verdict)
	}
}

func TestProjectsListSaysWhenNothingIsConfirmed(t *testing.T) {
	setupHome(t)
	out, _, err := runCLI(t, "projects", "list")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if !strings.Contains(out, "no project confirmed yet") {
		t.Fatalf("an empty registry must say so rather than print a bare header:\n%s", out)
	}
}

func TestProjectsConfirmRejectsAnUnknownPrivacy(t *testing.T) {
	setupHome(t)
	_, _, err := runCLI(t, "projects", "confirm", "/p", "--privacy", "maybe")
	if err == nil || !strings.Contains(err.Error(), "privacy must be") {
		t.Fatalf("an unreadable level must be refused: %v", err)
	}
}

func TestProjectsForgetMakesTheProjectAskAgain(t *testing.T) {
	setupHome(t)
	if _, errOut, err := runCLI(t, "projects", "confirm", "/p", "--privacy", "remote"); err != nil {
		t.Fatalf("confirm: %v (%s)", err, errOut)
	}
	if _, errOut, err := runCLI(t, "projects", "forget", "/p"); err != nil {
		t.Fatalf("forget: %v (%s)", err, errOut)
	}
	if _, _, err := runCLI(t, "projects", "forget", "/p"); err == nil {
		t.Fatal("forgetting an unregistered project is not a success")
	}
}

func TestSettleProjectsBlocksRemoteEgressForANewProject(t *testing.T) {
	home := setupHome(t)
	threads := []trace.Thread{{ID: "th-1", ProjectHint: "/Users/dev/brand-new"}}
	remote := config.Gateway{IsLocal: false}
	cmd, _, _ := newTestCmd(t)
	_, err := settleProjects(cmd, home, threads, remote)
	if err == nil || !strings.Contains(err.Error(), "has not been seen before") {
		t.Fatalf("a new project must not reach a remote gateway: %v", err)
	}
	out := err.Error()
	if !strings.Contains(out, "collider projects confirm") {
		t.Fatalf("the refusal must name the fix: %q", out)
	}
}

func TestSettleProjectsRecordsANewProjectOnALocalRun(t *testing.T) {
	home := setupHome(t)
	threads := []trace.Thread{{ID: "th-1", ProjectHint: "/Users/dev/brand-new"}}
	local := config.Gateway{IsLocal: true}
	cmd, _, stderr := newTestCmd(t)
	if _, err := settleProjects(cmd, home, threads, local); err != nil {
		t.Fatalf("a local run cannot leak, so it must not block: %v", err)
	}
	if !strings.Contains(stderr.String(), "recorded as local") {
		t.Fatalf("recording a project for the first time is worth one line: %q", stderr.String())
	}
	registry, err := projects.Load(home)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if verdict := registry.Decide("/Users/dev/brand-new"); verdict.Privacy != projects.Local {
		t.Fatalf("the settlement must be on disk: %+v", verdict)
	}
}

func TestSettleProjectsStaysQuietForAnEstablishedProject(t *testing.T) {
	home := setupHome(t)
	if _, errOut, err := runCLI(t, "projects", "confirm", "/Users/dev/known", "--privacy", "remote"); err != nil {
		t.Fatalf("confirm: %v (%s)", err, errOut)
	}
	cmd, _, stderr := newTestCmd(t)
	threads := []trace.Thread{{ID: "th-1", ProjectHint: "/Users/dev/known"}}
	if _, err := settleProjects(cmd, home, threads, config.Gateway{IsLocal: false}); err != nil {
		t.Fatalf("a confirmed remote project may be sent: %v", err)
	}
	if strings.Contains(stderr.String(), "not seen before") {
		t.Fatalf("re-announcing a known project every run is noise: %q", stderr.String())
	}
}

func TestDryRunRefusesAProjectThatWasNeverConfirmed(t *testing.T) {
	home := setupHome(t)
	remoteConfig(t, home)
	writeFrictionSessionAt(t, home, "/Users/dev/unconfirmed", "th-new")
	writeSkill(t, filepath.Join(home, "cache", "bases", "fixture"), "sysdbg")
	_, errOut, err := runCLI(t, "collide", "--session", frictionSessionPath(home), "--days", "30")
	if err == nil || !strings.Contains(err.Error(), "has not been seen before") {
		t.Fatalf("a dry run must not plan a transfer that is not allowed: %v (%s)", err, errOut)
	}
	if _, _, dryErr := runCLI(t, "collide", "--session", frictionSessionPath(home), "--days", "30", "--dry-run"); dryErr == nil || !strings.Contains(dryErr.Error(), "has not been seen before") {
		t.Fatalf("--dry-run must refuse too: %v", dryErr)
	}
}

func TestInspectRedactionStaysAvailableBeforeAProjectIsConfirmed(t *testing.T) {
	home := setupHome(t)
	remoteConfig(t, home)
	writeFrictionSessionAt(t, home, "/Users/dev/unconfirmed", "th-new")
	out, _, err := runCLI(t, "collide", "--session", frictionSessionPath(home), "--days", "30", "--inspect-redaction")
	if err != nil {
		t.Fatalf("L4 sends nothing; blocking the audit on the decision it informs is backwards: %v", err)
	}
	if !strings.Contains(out, "would leave this machine after masking") {
		t.Fatalf("the audit must still show what would leave:\n%s", out)
	}
}

// remoteConfig makes every gateway remote, which is what the first-seen rule keys on.
// It mirrors pointGateways instead of editing text: flipping is_local alone leaves the
// literal api_key that a remote gateway is not allowed to carry, and the config
// validator refuses to load the run at all.
func remoteConfig(t *testing.T, home string) {
	t.Helper()
	path := filepath.Join(home, "config.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var cfg config.Config
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		t.Fatalf("parse config: %v", err)
	}
	for name, gw := range cfg.Gateways {
		gw.Provider = "openai_compatible"
		gw.BaseURL = "http://127.0.0.1:1/v1"
		gw.APIKey = "${MEMORY_COLLIDER_TEST_KEY}"
		gw.IsLocal = false
		gw.PricingPer1M = config.Pricing{Input: 0.15, Output: 0.6}
		cfg.Gateways[name] = gw
	}
	saved, err := cfg.Marshal()
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := os.WriteFile(path, saved, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("MEMORY_COLLIDER_TEST_KEY", "test-key")
}

// frictionSessionPath is where writeFrictionSessionAt lands its fixture.
func frictionSessionPath(home string) string { return filepath.Join(home, "session.jsonl") }

// writeFrictionSessionAt writes a session that clears the friction screen and whose
// project directory is the given one.
func writeFrictionSessionAt(t *testing.T, home, project, threadID string) {
	t.Helper()
	lines := []string{
		`{"cwd":"` + project + `","message":{"role":"user","content":"帮我修一下构建，不要再猜了"}}`,
		`{"message":{"role":"assistant","content":[{"type":"tool_use","id":"tu_1","name":"bash","input":{"command":"make"}}]}}`,
		`{"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_1","is_error":true,"content":"make: *** [all] Error 2"}]}}`,
		`{"message":{"role":"assistant","content":[{"type":"tool_use","id":"tu_2","name":"bash","input":{"command":"make"}}]}}`,
		`{"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_2","is_error":true,"content":"make: *** [all] Error 2"}]}}`,
		`{"message":{"role":"user","content":"别猜了，先看日志"}}`,
	}
	if err := os.WriteFile(frictionSessionPath(home), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write session: %v", err)
	}
}

func TestSettleProjectsWithholdsAConfirmedLocalProjectInARemoteRun(t *testing.T) {
	home := setupHome(t)
	if _, errOut, err := runCLI(t, "projects", "confirm", "/Users/dev/client-work", "--privacy", "local"); err != nil {
		t.Fatalf("confirm: %v (%s)", err, errOut)
	}
	threads := []trace.Thread{{ID: "th-1", ProjectHint: "/Users/dev/client-work"}}
	cmd, _, _ := newTestCmd(t)
	withheld, err := settleProjects(cmd, home, threads, config.Gateway{IsLocal: false})
	if err != nil {
		t.Fatalf("a confirmed lock must not stop the run for every other project: %v", err)
	}
	if !withheld["/Users/dev/client-work"] {
		t.Fatalf("the lock must be reported so the caller can drop the threads: %+v", withheld)
	}
}

func TestFilterWithheldThreadsDropsLoudlyAndKeepsTheRest(t *testing.T) {
	threads := []trace.Thread{
		{ID: "th-local", ProjectHint: "/Users/dev/client-work"},
		{ID: "th-remote", ProjectHint: "/Users/dev/oss-work"},
		{ID: "th-local-2", ProjectHint: "/Users/dev/client-work"},
		{ID: "th-unattributed"},
	}
	withheld := map[string]bool{"/Users/dev/client-work": true}
	cmd, _, stderr := newTestCmd(t)
	kept, report := filterWithheldThreads(cmd, threads, withheld)
	if len(kept) != 2 {
		t.Fatalf("only the locked project's threads are dropped: %+v", kept)
	}
	for _, thread := range kept {
		if thread.ProjectHint == "/Users/dev/client-work" {
			t.Fatalf("a locked thread survived the filter: %+v", thread)
		}
	}
	if len(report) != 1 || report[0].Threads != 2 || report[0].Project != "/Users/dev/client-work" {
		t.Fatalf("the disclosure must count what the lock cost: %+v", report)
	}
	out := stderr.String()
	if !strings.Contains(out, "withheld 2 thread(s)") || !strings.Contains(out, "never leaves this machine") {
		t.Fatalf("a quiet absence reads as a clean week; the filter must disclose: %q", out)
	}
}

func TestFilterWithheldThreadsHonorsTheUnattributedSentinel(t *testing.T) {
	threads := []trace.Thread{
		{ID: "th-unattributed"},
		{ID: "th-attributed", ProjectHint: "/Users/dev/oss-work"},
	}
	withheld := map[string]bool{projects.Unattributed: true}
	cmd, _, _ := newTestCmd(t)
	kept, _ := filterWithheldThreads(cmd, threads, withheld)
	if len(kept) != 1 || kept[0].ID != "th-attributed" {
		t.Fatalf("unattributed threads withhold under their sentinel: %+v", kept)
	}
}

func TestFilterWithheldThreadsIsANoOpWithoutLocks(t *testing.T) {
	threads := []trace.Thread{{ID: "th-1", ProjectHint: "/Users/dev/oss-work"}}
	cmd, _, stderr := newTestCmd(t)
	kept, report := filterWithheldThreads(cmd, threads, nil)
	if len(kept) != 1 || len(report) != 0 {
		t.Fatalf("no locks means no filtering: %+v", kept)
	}
	if stderr.String() != "" {
		t.Fatalf("no locks means nothing to disclose: %q", stderr.String())
	}
}
