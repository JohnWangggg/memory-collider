package paths

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/testutil"
)

func TestHomeHonoursTheEnvironment(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(EnvHome, dir)

	got, err := Home()
	if err != nil {
		t.Fatalf("Home: %v", err)
	}
	if got != dir {
		t.Fatalf("Home = %q, want %q", got, dir)
	}
}

// A relative override must be resolved now: a later chdir would silently move
// the home directory out from under every command.
func TestHomeResolvesARelativeOverride(t *testing.T) {
	t.Setenv(EnvHome, filepath.Join("..", "relative-home"))

	got, err := Home()
	if err != nil {
		t.Fatalf("Home: %v", err)
	}
	if !filepath.IsAbs(got) {
		t.Fatalf("Home = %q, want an absolute path", got)
	}
	if filepath.Base(got) != "relative-home" {
		t.Fatalf("Home = %q, want it to end in relative-home", got)
	}
}

func TestHomeFallsBackToTheUserHome(t *testing.T) {
	t.Setenv(EnvHome, "")

	got, err := Home()
	if err != nil {
		t.Fatalf("Home: %v", err)
	}
	if filepath.Base(got) != ".memory-collider" {
		t.Fatalf("Home = %q, want it to end in .memory-collider", got)
	}
	if !filepath.IsAbs(got) {
		t.Fatalf("Home = %q, want an absolute path", got)
	}
}

func TestEnsureLayoutCreatesEveryDirectoryAt0700(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	if err := EnsureLayout(home); err != nil {
		t.Fatalf("EnsureLayout: %v", err)
	}

	for _, rel := range Layout() {
		path := filepath.Join(home, filepath.FromSlash(rel))
		mode, err := Perm(path)
		if err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		testutil.ExpectPermValue(t, mode, dirPerm)
	}
}

// The layout is what every other package assumes exists; a directory dropped
// from this list breaks a command far from here, so pin the ones with owners.
func TestLayoutCoversTheDirectoriesCommandsWriteTo(t *testing.T) {
	want := []string{
		"state",            // watermarks, review ledger, run lock, written.json
		"cache/upstreams",  // clones
		"cache/bases",      // the sync baseline (设计规格 §5.1)
		"cache/fetched",    // the newest upstream bytes
		"cache/stage1",     // --stage1-only checkpoints
		"canonical/global", // global canonical skills
		"canonical/projects",
		"reports",
		"history",
	}

	have := map[string]bool{}
	for _, rel := range Layout() {
		if have[rel] {
			t.Fatalf("%s is listed twice", rel)
		}
		have[rel] = true
	}
	for _, rel := range want {
		if !have[rel] {
			t.Fatalf("%s is missing from Layout()", rel)
		}
	}
}

func TestEnsureLayoutIsIdempotent(t *testing.T) {
	home := t.TempDir()
	for i := 0; i < 3; i++ {
		if err := EnsureLayout(home); err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
	}
}

// A file where a directory belongs is the one failure that cannot be repaired
// by retrying, so it has to name the path.
func TestEnsureLayoutNamesAFileInTheWay(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	if err := os.WriteFile(home, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}

	err := EnsureLayout(home)
	if err == nil {
		t.Fatal("EnsureLayout succeeded over a file")
	}
	if !strings.Contains(err.Error(), home) {
		t.Fatalf("error does not name the path: %v", err)
	}
}

func TestFileHelpersNameTheirFiles(t *testing.T) {
	home := "/tmp/collider"
	cases := map[string]string{
		ConfigFile(home):    filepath.Join(home, "config.yaml"),
		RedactionFile(home): filepath.Join(home, "redaction.yaml"),
		LockfileFile(home):  filepath.Join(home, "lockfile.json"),
		BindingsFile(home):  filepath.Join(home, "bindings.yaml"),
	}
	for got, want := range cases {
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
}

func TestPermReadsTheBitsAndReportsAMissingFile(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "check.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatalf("chmod: %v", err)
	}

	mode, err := Perm(script)
	if err != nil {
		t.Fatalf("Perm: %v", err)
	}
	testutil.ExpectPermValue(t, mode, 0o755)

	if _, err := Perm(filepath.Join(dir, "absent")); !os.IsNotExist(err) {
		t.Fatalf("Perm on a missing file = %v, want a not-exist error", err)
	}
}

func TestPortablePathFormsDoNotDependOnTheHost(t *testing.T) {
	for _, path := range []string{"/tmp/project", `C:\Users\dev\project`, `C:/Users/dev/project`, `\\server\share\project`} {
		if !IsAbs(path) {
			t.Fatalf("IsAbs(%q) = false", path)
		}
	}
	if IsAbs("project") || IsAbs("./project") {
		t.Fatal("relative paths must stay relative")
	}
	if got := Clean("/a/b/../c/"); got != "/a/c" {
		t.Fatalf("Clean must preserve a POSIX project key on every host: %q", got)
	}
}
