package trigger

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/testutil"
)

func TestEmbeddedSkillIsUsableByAHarness(t *testing.T) {
	if err := Verify(); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !strings.Contains(Content(), "collider collide --session") {
		t.Fatal("the trigger must name the one command it launches")
	}
	if !strings.Contains(Content(), "collider apply") {
		t.Fatal("the trigger must tell the human to run collider apply")
	}
}

func TestInstallIsIdempotentAndKeepsPermissions(t *testing.T) {
	dir := t.TempDir()
	path, wrote, err := Install(dir)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if !wrote {
		t.Fatal("first install must write")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	testutil.ExpectMode(t, info, 0o600)
	if _, wrote, err := Install(dir); err != nil || wrote {
		t.Fatalf("second install wrote again: wrote=%v err=%v", wrote, err)
	}
	installed, current := Installed(dir)
	if !installed || !current {
		t.Fatalf("Installed = %v/%v", installed, current)
	}
}

func TestInstalledDetectsDrift(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := Install(dir); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if err := os.WriteFile(Path(dir), []byte("---\nname: memory-collider\n---\nedited\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	installed, current := Installed(dir)
	if !installed || current {
		t.Fatalf("a hand-edited trigger must read as drifted: %v/%v", installed, current)
	}
}

func TestInstallRefusesToWriteThroughSymlink(t *testing.T) {
	root := t.TempDir()
	external := filepath.Join(root, "external", Name)
	if err := os.MkdirAll(external, 0o700); err != nil {
		t.Fatal(err)
	}
	skills := filepath.Join(root, "skills")
	if err := os.MkdirAll(skills, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, filepath.Join(skills, Name)); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if _, _, err := Install(skills); err == nil {
		t.Fatal("writing through an external symlink must be refused")
	}
	if _, err := os.ReadFile(filepath.Join(external, "SKILL.md")); err == nil {
		t.Fatal("the external target was written")
	}
}

func TestPathIsUnderTheSkillsDir(t *testing.T) {
	if got, want := Path("/tmp/skills"), filepath.Join("/tmp/skills", "memory-collider", "SKILL.md"); got != want {
		t.Fatalf("Path = %q", got)
	}
}
