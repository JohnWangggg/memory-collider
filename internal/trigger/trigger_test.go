package trigger

import (
	"errors"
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
	path, wrote, err := Install(dir, false)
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
	if _, wrote, err := Install(dir, false); err != nil || wrote {
		t.Fatalf("second install wrote again: wrote=%v err=%v", wrote, err)
	}
	installed, current := Installed(dir)
	if !installed || !current {
		t.Fatalf("Installed = %v/%v", installed, current)
	}
}

func TestInstalledDetectsDrift(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := Install(dir, false); err != nil {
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
	if _, _, err := Install(skills, false); err == nil {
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

// `trigger status` told the reader to reinstall with --force, which is only honest if
// the plain call refuses to overwrite. It did not: the file was replaced and a hand
// edit in it disappeared — the one thing every other write path in this tool
// preserves.
func TestInstallRefusesToOverwriteAHandEditWithoutForce(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := Install(dir, false); err != nil {
		t.Fatalf("Install: %v", err)
	}
	edited := Content() + "\n- a line the user added\n"
	if err := os.WriteFile(Path(dir), []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, _, err := Install(dir, false); !errors.Is(err, ErrStale) {
		t.Fatalf("a plain install must refuse a hand-edited trigger, got %v", err)
	}
	kept, err := os.ReadFile(Path(dir))
	if err != nil || string(kept) != edited {
		t.Fatalf("the hand edit must survive a refused install: %v %q", err, kept)
	}

	if _, wrote, err := Install(dir, true); err != nil || !wrote {
		t.Fatalf("--force must replace it: wrote=%v err=%v", wrote, err)
	}
	now, err := os.ReadFile(Path(dir))
	if err != nil || string(now) != Content() {
		t.Fatalf("--force must write the embedded copy: %v", err)
	}
}
