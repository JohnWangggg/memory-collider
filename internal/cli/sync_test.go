package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/paths"
)

// An empty run is still a run: a consumer that parses stdout gets a document
// before the exit status explains why nothing happened.
func TestSyncJSONEmptyRunStillEmitsTheDocument(t *testing.T) {
	home := setupHome(t)

	out, _, err := runCLI(t, "--home", home, "sync", "--json")
	if err == nil {
		t.Fatalf("no upstreams must still be a non-zero run")
	}
	var doc struct {
		Upstreams []map[string]any `json:"upstreams"`
		DryRun    bool             `json:"dry_run"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, out)
	}
	if doc.Upstreams == nil || len(doc.Upstreams) != 0 {
		t.Fatalf("upstreams = %#v, want []", doc.Upstreams)
	}
	if doc.DryRun {
		t.Fatalf("dry_run = true on a run that was not a dry run")
	}
}

// addLocalUpstream appends one local_dir subscription to the generated config.
func addLocalUpstream(t *testing.T, home, dir string) {
	t.Helper()
	path := paths.ConfigFile(home)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	cfg.Upstreams = append(cfg.Upstreams, config.Upstream{Name: "local-one", Type: "local_dir", Path: dir})
	if err := config.Save(cfg, path); err != nil {
		t.Fatalf("save config: %v", err)
	}
}

// A sync that never started (no cache root) used to dereference the nil lockfile
// it got back and panic. The failure has to be an exit status, not a stack trace.
func TestSyncReportsAMissingCacheRootInsteadOfPanicking(t *testing.T) {
	home := setupHome(t)
	addLocalUpstream(t, home, t.TempDir())

	// A file where the cache root must be a directory: MkdirAll fails and Sync
	// returns no lockfile at all.
	cacheRoot := filepath.Join(home, "cache", "upstreams")
	if err := os.RemoveAll(cacheRoot); err != nil {
		t.Fatalf("clear cache: %v", err)
	}
	if err := os.WriteFile(cacheRoot, []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	out, errOut, err := runCLI(t, "sync")
	if err == nil {
		t.Fatalf("a sync that could not start must not exit 0:\n%s\n%s", out, errOut)
	}
	if exitCode(err) != 1 {
		t.Fatalf("exit code = %d (%v), want 1", exitCode(err), err)
	}
}

// A lockfile that could not be written means the next run re-fetches everything.
// Exiting 0 told cron the pin was in place.
func TestSyncFailsLoudWhenTheLockfileCannotBeWritten(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("chmod directory permissions do not make a Windows directory read-only")
	}
	home := setupHome(t)
	addLocalUpstream(t, home, t.TempDir())

	// The lockfile is written last and lives directly in the home; everything
	// before it writes into subdirectories that keep their own permissions. So a
	// home the process cannot create files in is exactly "the pin cannot land".
	// (A symlink no longer works as a fixture: atomic writes replace the link.
	// See paths.TestWriteFileReplacesASymlinkInsteadOfWritingThroughIt.)
	broken := paths.LockfileFile(home)
	if err := os.Chmod(home, 0o500); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(home, 0o700) })

	out, _, err := runCLI(t, "sync")
	if err == nil {
		t.Fatalf("a lockfile that could not be written must not exit 0:\n%s", out)
	}
	if exitCode(err) != 1 {
		t.Fatalf("exit code = %d (%v), want 1", exitCode(err), err)
	}
	if !strings.Contains(err.Error(), "re-fetches everything") {
		t.Fatalf("the failure must name the consequence: %v", err)
	}
	if strings.Contains(out, "lockfile: "+broken) {
		t.Fatalf("stdout must not claim the pin was written:\n%s", out)
	}
	if !strings.Contains(out, "lockfile: not written") {
		t.Fatalf("stdout must say the pin was not written:\n%s", out)
	}
}
