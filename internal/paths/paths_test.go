package paths

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
		if mode != dirPerm {
			t.Fatalf("%s has mode %v, want %v", rel, mode, dirPerm)
		}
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
		ConfigFile(home):    "/tmp/collider/config.yaml",
		RedactionFile(home): "/tmp/collider/redaction.yaml",
		LockfileFile(home):  "/tmp/collider/lockfile.json",
		BindingsFile(home):  "/tmp/collider/bindings.yaml",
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
	if mode&0o111 == 0 {
		t.Fatalf("Perm = %v, want the executable bits kept", mode)
	}

	if _, err := Perm(filepath.Join(dir, "absent")); !os.IsNotExist(err) {
		t.Fatalf("Perm on a missing file = %v, want a not-exist error", err)
	}
}
