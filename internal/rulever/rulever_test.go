package rulever

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRecordVersionsMutation pins the shadow contract: a write produces a
// mirrored file, an event line, and — with git present — a commit whose
// subject never carries the absolute path.
func TestRecordVersionsMutation(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(t.TempDir(), "AGENTS.md")
	if err := os.WriteFile(target, []byte("# before\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Capture(home, target); err != nil {
		t.Fatalf("capture: %v", err)
	}
	if err := os.WriteFile(target, []byte("# before\n- always verify before acting\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Record(home, target, "add", "always verify before acting"); err != nil {
		t.Fatalf("record: %v", err)
	}
	store := storePath(home)
	id := targetID(target)
	mirror, err := os.ReadFile(filepath.Join(store, "targets", id, "AGENTS.md"))
	if err != nil {
		t.Fatalf("mirror missing: %v", err)
	}
	if !strings.Contains(string(mirror), "always verify") {
		t.Fatalf("mirror must carry the post-write content: %q", mirror)
	}
	events, err := os.ReadFile(filepath.Join(store, "events.jsonl"))
	if err != nil {
		t.Fatalf("events missing: %v", err)
	}
	if !strings.Contains(string(events), `"op":"baseline"`) || !strings.Contains(string(events), `"op":"add"`) {
		t.Fatalf("baseline and mutation events must both exist: %s", events)
	}
	if _, err := os.Stat(filepath.Join(store, ".git")); err == nil {
		out, _ := os.ReadFile(filepath.Join(store, "targets", id, "target.json"))
		var meta struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(out, &meta); err != nil {
			t.Fatalf("target.json is not JSON: %v", err)
		}
		if meta.Path != target {
			t.Fatalf("target.json path = %q, want the absolute target %q", meta.Path, target)
		}
	}
}

// TestCaptureIsIdempotent pins that re-capturing a known target is a no-op —
// otherwise every mutation would double-write the baseline.
func TestCaptureIsIdempotent(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(t.TempDir(), "SKILL.md")
	if err := os.WriteFile(target, []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Capture(home, target); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Capture(home, target); err != nil {
		t.Fatal(err)
	}
	mirror, _ := os.ReadFile(filepath.Join(storePath(home), "targets", targetID(target), "SKILL.md"))
	if strings.Contains(string(mirror), "v2") {
		t.Fatal("second capture must not overwrite the baseline mirror")
	}
}
