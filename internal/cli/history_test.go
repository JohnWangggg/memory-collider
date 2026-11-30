package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRollbackBySkillRestoresTheNewestBackup(t *testing.T) {
	home := setupHome(t)
	const name = "systematic-debugging"
	// Stamps sort by name, so these two are the newest backups in the history no
	// matter what `collider init` wrote while setting the home up. This is the layout a
	// binary from before the transaction rework left behind, which rollback still
	// has to read.
	older := filepath.Join(home, "history", "29990101T000000Z", name, "SKILL.md")
	newer := filepath.Join(home, "history", "29990101T000001Z", name, "SKILL.md")
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	write(older, "---\nname: systematic-debugging\n---\n\nold body\n")
	write(newer, "---\nname: systematic-debugging\n---\n\nnew body\n")

	dest := filepath.Join(home, "canonical", "global", name, "SKILL.md")
	write(dest, "---\nname: systematic-debugging\n---\n\ncurrent body\n")

	out, errOut, err := runCLI(t, "rollback", name)
	if err != nil {
		t.Fatalf("rollback: %v\n%s", err, errOut)
	}
	if !strings.Contains(out, "29990101T000001Z") {
		t.Fatalf("rollback must report the newest stamp, got: %s", out)
	}
	raw, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read restored skill: %v", err)
	}
	if !strings.Contains(string(raw), "new body") {
		t.Fatalf("rollback restored the oldest backup: %q", raw)
	}
}
