package upstream

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The lockfile is the only record of what was fetched. A truncated one makes the
// next sync re-clone every upstream, so the write must never leave a half file.
func TestSaveLeavesThePreviousLockfileWhenItCannotWrite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("chmod directory permissions do not make a Windows directory read-only")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "lockfile.json")

	first := &Lockfile{Version: "1", Upstreams: map[string]LockEntry{
		"fixture": {Type: "local_dir", Path: "/tmp/fixture", Commit: "one"},
	}}
	if err := first.Save(path); err != nil {
		t.Fatalf("first save: %v", err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	second := &Lockfile{Version: "1", Upstreams: map[string]LockEntry{
		"fixture": {Type: "local_dir", Path: "/tmp/fixture", Commit: "two"},
	}}
	if err := second.Save(path); err == nil {
		t.Fatal("Save succeeded in a read-only directory")
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the previous lockfile is gone: %v", err)
	}
	if string(after) != string(before) {
		t.Fatalf("the previous lockfile was rewritten despite the failure:\n%s", after)
	}
}

func TestSaveLeavesNoTemporaryFileBehind(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "lockfile.json")

	lock := &Lockfile{Version: "1", Upstreams: map[string]LockEntry{
		"fixture": {Type: "local_dir", Path: "/tmp/fixture", Commit: "one"},
	}}
	if err := lock.Save(path); err != nil {
		t.Fatalf("save: %v", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "lockfile.json" {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Fatalf("directory holds %s, want only lockfile.json", strings.Join(names, ", "))
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.HasSuffix(string(raw), "\n") {
		t.Fatal("the lockfile does not end in a newline")
	}
}
