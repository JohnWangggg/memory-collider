package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/audit"
)

// writeProjectRules seeds a project root with an AGENTS.md carrying a
// memory-collider marker block — the only place project mode may look for rules.
func writeProjectRules(t *testing.T, root string, bullets ...string) {
	t.Helper()
	var body strings.Builder
	body.WriteString("# Project notes\n\nHand-written prose the audit must ignore.\n\n")
	body.WriteString("<!-- memory-collider-rules:start -->\n")
	for _, bullet := range bullets {
		body.WriteString("- " + bullet + "\n")
	}
	body.WriteString("<!-- memory-collider-rules:end -->\n")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatalf("mkdir project: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte(body.String()), 0o600); err != nil {
		t.Fatalf("write AGENTS.md: %v", err)
	}
}

// writeSessionFor seeds one claude jsonl session whose cwd is the given
// project root — the ProjectHint the thread routing matches on. The tag makes
// every session's text unique, because two sessions with identical content are
// cross-source duplicates and trace.Dedupe would merge them into one thread.
func writeSessionFor(t *testing.T, home, root, name string) {
	t.Helper()
	escaped := strings.ReplaceAll(root, `\`, `\\`)
	tag := strings.TrimSuffix(name, ".jsonl")
	writeAuditSession(t, home, name,
		`{"cwd":"`+escaped+`","message":{"role":"user","content":"the build output is confusing in `+tag+`"}}`,
		`{"cwd":"`+escaped+`","message":{"role":"assistant","content":"let me read it"}}`,
	)
}

func resolvedRoot(t *testing.T, root string) string {
	t.Helper()
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(root)
}

// TestProjectAuditJudgesOnlyOwnThreads is the routing contract of 设计规格
// §13.1: two projects each with rules and each with one session in the window;
// auditing project A must judge exactly one thread (A's), must never ask the
// prescreen gate (project membership is the relevance signal), and must record
// the verdicts under the project's own ledger identity.
func TestProjectAuditJudgesOnlyOwnThreads(t *testing.T) {
	home, judge, gate := seedAuditHome(t)
	projectA := filepath.Join(t.TempDir(), "project-a")
	projectB := filepath.Join(t.TempDir(), "project-b")
	writeProjectRules(t, projectA, "Always run the tests before declaring the fix done")
	writeProjectRules(t, projectB, "Never edit the generated protobuf files by hand")
	writeSessionFor(t, home, projectA, "sess-a.jsonl")
	writeSessionFor(t, home, projectB, "sess-b.jsonl")

	if _, stderr, err := runCLI(t, "audit", "--project", projectA, "--days", "30"); err != nil {
		t.Fatalf("audit --project: %v\nstderr: %s", err, stderr)
	}
	if got := judge.Load(); got != 1 {
		t.Fatalf("exactly one thread belongs to project A, got %d judge call(s)", got)
	}
	if got := gate.Load(); got != 0 {
		t.Fatalf("project mode must skip the prescreen gate entirely, got %d gate call(s)", got)
	}
	rows, err := audit.LoadLedger(home)
	if err != nil {
		t.Fatalf("load ledger: %v", err)
	}
	if len(rows) == 0 {
		t.Fatal("the judged thread must have written ledger rows")
	}
	want := "project:" + resolvedRoot(t, projectA)
	for _, row := range rows {
		if row.Skill != want {
			t.Fatalf("ledger identity must be %q, got %q", want, row.Skill)
		}
	}
	counts := map[string]int{}
	for _, row := range rows {
		counts[row.Verdict]++
	}
	if counts[audit.Compliant] == 0 {
		t.Fatalf("the stub judged rule 0 compliant; the ledger must show it: %v", counts)
	}
}

// TestProjectAuditRotationCoversEveryProject seeds two projects and runs
// --projects: both must be audited, each under its own ledger identity.
func TestProjectAuditRotationCoversEveryProject(t *testing.T) {
	home, judge, _ := seedAuditHome(t)
	projectA := filepath.Join(t.TempDir(), "project-a")
	projectB := filepath.Join(t.TempDir(), "project-b")
	writeProjectRules(t, projectA, "Always run the tests before declaring the fix done")
	writeProjectRules(t, projectB, "Never edit the generated protobuf files by hand")
	writeSessionFor(t, home, projectA, "sess-a.jsonl")
	writeSessionFor(t, home, projectB, "sess-b.jsonl")
	// The rotation's project set is the configured registry plus the apply
	// history (设计规格 §13.2); these projects are known through the history half.
	stateDir := filepath.Join(home, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatalf("mkdir state: %v", err)
	}
	var lines []string
	for _, root := range []string{projectA, projectB} {
		raw, err := json.Marshal(appliedEntry{At: "2026-11-01T10:00:00Z", Skill: "x", CollisionType: "new_rule", Path: filepath.Join(root, "AGENTS.md")})
		if err != nil {
			t.Fatalf("marshal applied row: %v", err)
		}
		lines = append(lines, string(raw))
	}
	if err := os.WriteFile(filepath.Join(stateDir, "applied.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write applied.jsonl: %v", err)
	}

	if _, stderr, err := runCLI(t, "audit", "--projects", "--days", "30"); err != nil {
		t.Fatalf("audit --projects: %v\nstderr: %s", err, stderr)
	}
	if got := judge.Load(); got != 2 {
		t.Fatalf("each project contributes exactly one thread, got %d judge call(s)", got)
	}
	rows, err := audit.LoadLedger(home)
	if err != nil {
		t.Fatalf("load ledger: %v", err)
	}
	keys := map[string]bool{}
	for _, row := range rows {
		keys[row.Skill] = true
	}
	for _, root := range []string{projectA, projectB} {
		if !keys["project:"+resolvedRoot(t, root)] {
			t.Fatalf("the ledger must carry rows for %s, got keys %v", root, keys)
		}
	}
}

// TestProjectAuditRulelessProjectErrors pins the explicit-mode contract:
// asking by name about a project with no marker rules is an error, because
// silence would read as "the rules are fine".
func TestProjectAuditRulelessProjectErrors(t *testing.T) {
	home, _, _ := seedAuditHome(t)
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "AGENTS.md"), []byte("# just prose\n"), 0o600); err != nil {
		t.Fatalf("write AGENTS.md: %v", err)
	}
	writeSessionFor(t, home, project, "sess.jsonl")

	if _, _, err := runCLI(t, "audit", "--project", project, "--days", "30"); err == nil {
		t.Fatal("a project without a memory-collider rules block must error")
	} else if !strings.Contains(err.Error(), "no memory-collider rules block") {
		t.Fatalf("the error must name the missing rules block: %v", err)
	}
}

// TestProjectAuditEmptyWindowRecordsNothing is the honest-empty-window
// contract: a project whose window holds no threads writes no ledger rows,
// because an all-unobserved ledger here would fabricate absence evidence no
// thread ever backed.
func TestProjectAuditEmptyWindowRecordsNothing(t *testing.T) {
	home, judge, _ := seedAuditHome(t)
	project := filepath.Join(t.TempDir(), "quiet-project")
	writeProjectRules(t, project, "Always run the tests before declaring the fix done")
	// The one session belongs to a different project entirely.
	other := filepath.Join(t.TempDir(), "other-project")
	writeSessionFor(t, home, other, "sess-other.jsonl")

	if _, stderr, err := runCLI(t, "audit", "--project", project, "--days", "30"); err != nil {
		t.Fatalf("an empty window is not an error: %v\nstderr: %s", err, stderr)
	}
	if got := judge.Load(); got != 0 {
		t.Fatalf("no thread belongs to the project, so nothing may be judged, got %d call(s)", got)
	}
	rows, err := audit.LoadLedger(home)
	if err != nil {
		t.Fatalf("load ledger: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("an empty window must record nothing, got %d row(s)", len(rows))
	}
}

// TestProjectAndSkillFlagsAreMutuallyExclusive pins the mode boundary: the two
// modes answer different questions and combining them is an error, not a
// silent precedence.
func TestProjectAndSkillFlagsAreMutuallyExclusive(t *testing.T) {
	home, _, _ := seedAuditHome(t)
	_ = home
	for _, args := range [][]string{
		{"audit", "--skill", "systematic-debugging", "--project", "/tmp/x"},
		{"audit", "--skill", "systematic-debugging", "--projects"},
	} {
		if _, _, err := runCLI(t, args...); err == nil {
			t.Fatalf("%v must error", args)
		} else if !strings.Contains(err.Error(), "mutually exclusive") {
			t.Fatalf("%v: the error must name the mutual exclusion: %v", args, err)
		}
	}
}
