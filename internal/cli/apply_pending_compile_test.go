package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pendingCompileFixture(t *testing.T) (home, target string) {
	t.Helper()
	home = setupHome(t)
	// Canonical only: every target is behind, which is exactly the state
	// `collider status` reports as "N file(s) to compile; run `collider apply`".
	writeSkill(t, filepath.Join(home, "canonical", "global"), "systematic-debugging")
	target = filepath.Join(home, "out", "claude", "skills", "systematic-debugging", "SKILL.md")
	if _, err := os.Stat(target); err == nil {
		t.Fatal("the fixture must start with the target missing")
	}
	return home, target
}

// status tells the user to run `apply` for the drift it prints, and apply used to
// answer "no reports yet" — a dead end whose only exit was re-adopting the skill,
// which throws away the canonical edit the compile was meant to publish.
func TestApplyFinishesAPendingCompileWithoutAReport(t *testing.T) {
	home, target := pendingCompileFixture(t)

	out, errOut, err := runCLI(t, "apply")
	if err != nil {
		t.Fatalf("apply must finish the pending compile, not refuse: %v\n%s", err, errOut)
	}
	if !strings.Contains(out, "pending compile was finished") {
		t.Fatalf("the run must say what it did instead of \"nothing to apply\":\n%s", out)
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("the target was not compiled: %v", err)
	}
	if !strings.Contains(string(raw), "Read the failing output first.") {
		t.Fatalf("the target does not carry the canonical body:\n%s", raw)
	}
	status, _, err := runCLI(t, "status")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !strings.Contains(status, "in sync") {
		t.Fatalf("status still reports drift after the compile:\n%s", status)
	}
	if home == "" {
		t.Fatal("unreachable")
	}
}

// A filter is an explicit request for named collisions. Compiling the whole
// canonical tree under it is the silent widening the filter semantics exist to
// prevent, so the dead end stays a dead end — but it must still say why.
func TestApplyDoesNotCompileUnderAFilter(t *testing.T) {
	_, target := pendingCompileFixture(t)

	_, _, err := runCLI(t, "apply", "--filter", "severity=high")
	if err == nil {
		t.Fatal("a filter with no report must stay an error")
	}
	var coded *exitError
	if !errors.As(err, &coded) || coded.code != 2 {
		t.Fatalf("exit code = %v, want 2: %v", coded, err)
	}
	if _, statErr := os.Stat(target); statErr == nil {
		t.Fatal("a filtered run must not compile the canonical tree")
	}
}

// --dry-run writes nothing, and it must still be able to answer "what would
// apply do": a plan nobody can read is why the drift went unnoticed.
func TestApplyDryRunPreviewsAPendingCompile(t *testing.T) {
	_, target := pendingCompileFixture(t)

	out, errOut, err := runCLI(t, "apply", "--dry-run")
	if err != nil {
		t.Fatalf("dry run: %v\n%s", err, errOut)
	}
	if !strings.Contains(out, "dry run: nothing written") || !strings.Contains(out, "would finish the pending compile") {
		t.Fatalf("the dry run must not claim the work is done:\n%s", out)
	}
	if !strings.Contains(out, target) {
		t.Fatalf("the dry run must name the file it would write:\n%s", out)
	}
	if _, statErr := os.Stat(target); statErr == nil {
		t.Fatal("a dry run wrote the target")
	}
}

// The compile is a transaction like any other: one stamp, and rollback undoes it.
// Without this the drift-clearing path would be the one write a user cannot take
// back.
func TestAPendingCompileIsRollbackable(t *testing.T) {
	home, target := pendingCompileFixture(t)

	if _, errOut, err := runCLI(t, "apply"); err != nil {
		t.Fatalf("apply: %v\n%s", err, errOut)
	}
	stamps := listBackupStamps(home)
	if len(stamps) != 1 {
		t.Fatalf("a compile-only run must leave one stamp, got %v", stamps)
	}
	if _, errOut, err := runCLI(t, "rollback", stamps[0]); err != nil {
		t.Fatalf("rollback: %v\n%s", err, errOut)
	}
	if _, statErr := os.Stat(target); statErr == nil {
		t.Fatal("rollback left the compiled target behind")
	}
}

// The advice has to name a command that works and cannot cost the user their
// edit: adopt copies the skill's source over canonical/, which is the very edit
// the drift is made of.
func TestStatusCompileAdviceNamesOnlyApplyAndWorks(t *testing.T) {
	home, _ := pendingCompileFixture(t)

	out, _, err := runCLI(t, "status")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !strings.Contains(out, "to compile; run `collider apply`") {
		t.Fatalf("status must name the command that finishes the compile:\n%s", out)
	}
	if strings.Contains(out, "collider adopt") {
		t.Fatalf("adopt overwrites canonical/ with the skill's source; it is not the fix:\n%s", out)
	}

	if _, errOut, err := runCLI(t, "apply"); err != nil {
		t.Fatalf("the advice must work: %v\n%s", err, errOut)
	}
	after, _, err := runCLI(t, "status")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if strings.Contains(after, "to compile") {
		t.Fatalf("the advice did not clear the drift it named:\n%s", after)
	}
	if home == "" {
		t.Fatal("unreachable")
	}
}
