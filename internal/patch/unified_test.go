package patch

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnifiedDiffAppliesWithGit(t *testing.T) {
	before := "---\nname: demo\ndescription: d\n---\n## Core Rules\n- Read the failing output first.\n\n## Local Constraints\n- GOPROXY=off\n"
	after := "---\nname: demo\ndescription: d\n---\n## Core Rules\n- Read the failing output first.\n- Read it verbatim.\n\n## Local Constraints\n- GOPROXY=off\n"

	diff := UnifiedDiff("SKILL.md", before, after)
	t.Logf("diff:\n%s", diff)

	dir := t.TempDir()
	cmd := exec.Command("git", "init", "-b", "main")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "p.patch"), []byte(diff), 0o644); err != nil {
		t.Fatal(err)
	}
	apply := exec.Command("git", "-c", "core.autocrlf=false", "apply", "p.patch")
	apply.Dir = dir
	if out, err := apply.CombinedOutput(); err != nil {
		t.Fatalf("git apply: %v %s\n%s", err, out, diff)
	}
	got, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != after {
		t.Fatalf("applied content mismatch:\n%q\nwant\n%q", got, after)
	}
}

// A patch that appends at end of file is where a wrong line count shows up first:
// the last line has a trailing newline, so an extra empty line makes the hunk
// claim a line the file does not have and `git apply` refuses it.
func TestUnifiedDiffAppliesAnAppendAtEndOfFile(t *testing.T) {
	before := "---\nname: demo\ndescription: d\n---\n## Core Rules\n- Read the failing output first.\n"
	after := "---\nname: demo\ndescription: d\n---\n## Core Rules\n- Read the failing output first.\n- Read it verbatim.\n\n"
	assertGitApplies(t, before, after)
}

func TestUnifiedDiffAppliesWhenTheFileHasNoTrailingNewline(t *testing.T) {
	before := "---\nname: demo\ndescription: d\n---\n## Core Rules\n- Read the failing output first."
	after := "---\nname: demo\ndescription: d\n---\n## Core Rules\n- Read the failing output first.\n- Read it verbatim."
	assertGitApplies(t, before, after)
}

func TestUnifiedDiffAppliesAMultiHunkEdit(t *testing.T) {
	var before, after string
	for i := 0; i < 40; i++ {
		before += "line " + string(rune('a'+i%26)) + "\n"
		after += "line " + string(rune('a'+i%26)) + "\n"
	}
	after = strings.Replace(after, "line a\n", "line a!\n", 1)
	after = strings.Replace(after, "line m\n", "line m!\n", 1)
	assertGitApplies(t, before, after)
}

func TestUnifiedDiffOfUnchangedContentIsEmpty(t *testing.T) {
	if got := UnifiedDiff("SKILL.md", "same\n", "same\n"); got != "" {
		t.Fatalf("no change must produce no patch, got %q", got)
	}
}

// assertGitApplies writes before into a fresh repository, applies the generated
// patch with git, and requires the result to equal after byte for byte.
func assertGitApplies(t *testing.T, before, after string) {
	t.Helper()
	diff := UnifiedDiff("SKILL.md", before, after)
	if diff == "" {
		t.Fatal("expected a patch")
	}
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(before), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "p.patch"), []byte(diff), 0o644); err != nil {
		t.Fatalf("write patch: %v", err)
	}
	mustGit(t, dir, "apply", "p.patch")
	got, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		t.Fatalf("read result: %v", err)
	}
	if string(got) != after {
		t.Fatalf("applied content mismatch:\n got %q\nwant %q\npatch:\n%s", got, after, diff)
	}
}

func mustGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "core.autocrlf=false"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}
