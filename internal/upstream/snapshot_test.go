package upstream

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/paths"
)

// syncOnce points a local_dir upstream at src and runs one sync, so a test can
// move the upstream forwards between runs.
func syncOnce(t *testing.T, home, src string) Result {
	t.Helper()
	cfg := &config.Config{Upstreams: []config.Upstream{{Name: "local", Type: "local_dir", Path: src}}}
	results, _, err := Sync(cfg, home, "")
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if len(results) != 1 || results[0].Error != nil {
		t.Fatalf("results = %+v", results)
	}
	return results[0]
}

func readSnapshot(t *testing.T, dir string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, SkillFileName))
	if err != nil {
		t.Fatalf("read snapshot %s: %v", dir, err)
	}
	return string(raw)
}

// The base snapshot is the baseline a reviewer compares against. Overwriting it on
// every sync would make the upstream's own rewrites look like something the user
// had always written, so every upstream_upgrade collision would vanish.
func TestSnapshotBaseSurvivesLaterSyncs(t *testing.T) {
	src := t.TempDir()
	writeSkill(t, src, "alpha", "---\nname: alpha\n---\nv1 baseline\n")

	home := t.TempDir()
	if err := paths.EnsureLayout(home); err != nil {
		t.Fatalf("layout: %v", err)
	}
	syncOnce(t, home, src)

	writeSkill(t, src, "alpha", "---\nname: alpha\n---\nv2 upstream rewrite\n")
	syncOnce(t, home, src)

	if got := readSnapshot(t, BaseDir(home, "local", "alpha")); got != "---\nname: alpha\n---\nv1 baseline\n" {
		t.Fatalf("base must keep the first snapshot, got %q", got)
	}
	if got := readSnapshot(t, FetchedDir(home, "local", "alpha")); got != "---\nname: alpha\n---\nv2 upstream rewrite\n" {
		t.Fatalf("fetched must follow the upstream, got %q", got)
	}
}

// A cache written before the split has only cache/bases. The first sync after the
// upgrade must not adopt the current upstream as the baseline: that would silently
// bless whatever the upstream changed while the old version was installed.
func TestSnapshotBaseIsNotRewrittenFromAPreSplitCache(t *testing.T) {
	home := t.TempDir()
	if err := paths.EnsureLayout(home); err != nil {
		t.Fatalf("layout: %v", err)
	}
	legacy := BaseDir(home, "local", "alpha")
	if err := os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(legacy, SkillFileName), []byte("old baseline\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	src := t.TempDir()
	writeSkill(t, src, "alpha", "---\nname: alpha\n---\nnew upstream\n")
	syncOnce(t, home, src)

	if got := readSnapshot(t, legacy); got != "old baseline\n" {
		t.Fatalf("a pre-split base must be left alone, got %q", got)
	}
	if got := readSnapshot(t, FetchedDir(home, "local", "alpha")); got != "---\nname: alpha\n---\nnew upstream\n" {
		t.Fatalf("fetched = %q", got)
	}
}

// Removing the authority for a skill has to clear both snapshots. A leftover
// fetched body would keep the retired upstream text in the Stage 2 payload.
func TestPruneBasesClearsFetchedToo(t *testing.T) {
	src := t.TempDir()
	writeSkill(t, src, "alpha", "---\nname: alpha\n---\n# alpha\n")
	writeSkill(t, src, "beta", "---\nname: beta\n---\n# beta\n")

	home := t.TempDir()
	if err := paths.EnsureLayout(home); err != nil {
		t.Fatalf("layout: %v", err)
	}
	syncOnce(t, home, src)

	if err := os.RemoveAll(filepath.Join(src, "beta")); err != nil {
		t.Fatalf("remove beta: %v", err)
	}
	syncOnce(t, home, src)

	for _, dir := range []string{BaseDir(home, "local", "beta"), FetchedDir(home, "local", "beta")} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("%s survived the prune (err %v)", dir, err)
		}
	}
	if _, err := os.Stat(FetchedDir(home, "local", "alpha")); err != nil {
		t.Fatalf("alpha's fetched snapshot must survive: %v", err)
	}
}
