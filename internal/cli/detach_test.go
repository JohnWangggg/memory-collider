package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

// copy_detach has to survive the trip from the plan into the writer: the link is
// removed, a real file takes its place, and the linked tree keeps the bytes it
// had. Writing through the link instead would edit somebody else's directory, and
// removing `<link>/SKILL.md` first would delete their file.
func TestCopyDetachReplacesTheLinkAndLeavesTheLinkedTreeAlone(t *testing.T) {
	home := setupHome(t)
	dest := writeSecondSkill(t, home, "sysdbg")

	cfg, err := config.Load(filepath.Join(home, "config.yaml"))
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	target := cfg.Scopes.Global.Targets[0]
	target.SymlinkPolicy = "copy_detach"
	cfg.Scopes.Global.Targets[0] = target

	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "SKILL.md"), []byte("their own bytes\n"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	link := filepath.Join(target.Path, "sysdbg")
	if err := os.MkdirAll(target.Path, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	raw, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read canonical: %v", err)
	}
	entry := skill.Skill{
		Name:        "sysdbg",
		Description: "Second skill for the shared file",
		LocalPath:   dest,
		Local:       string(raw),
		Body:        string(raw),
		HasLocal:    true,
		Assets:      skill.AssetSet{},
	}

	tx := newTransaction(home, false)
	if _, err := installSkills(cfg, []skill.Skill{entry}, tx); err != nil {
		t.Fatalf("installSkills: %v", err)
	}
	if err := tx.commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	info, err := os.Lstat(link)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("%s is still a symlink", link)
	}
	written, err := os.ReadFile(filepath.Join(link, "SKILL.md"))
	if err != nil {
		t.Fatalf("read copy: %v", err)
	}
	if !strings.Contains(string(written), "name: sysdbg") {
		t.Fatalf("the copy did not land: %q", written)
	}
	theirs, err := os.ReadFile(filepath.Join(outside, "SKILL.md"))
	if err != nil {
		t.Fatalf("read theirs: %v", err)
	}
	if string(theirs) != "their own bytes\n" {
		t.Fatalf("the linked tree was edited through the link: %q", theirs)
	}
}
