package watermark

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/friction"
	"github.com/johnwangggg/memory-collider/internal/trace"

	"github.com/johnwangggg/memory-collider/internal/testutil"
)

func thread(id string, indices ...int) trace.Thread {
	out := trace.Thread{ID: id, Source: "omp", SpaceID: "default"}
	for _, index := range indices {
		out.Messages = append(out.Messages, trace.Message{Index: index, Role: "user", Content: "x"})
	}
	return out
}

func TestFirstRunConsumesEverything(t *testing.T) {
	store, err := Load(t.TempDir())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, fresh := store.Consumed(thread("t1", 0, 1, 2)); !fresh {
		t.Fatal("a thread seen for the first time must be read")
	}
}

func TestRecordedThreadIsSkippedOnceItHasNothingNew(t *testing.T) {
	home := t.TempDir()
	store, err := Load(home)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	store.Record(thread("t1", 0, 1, 2), "collide-1.json")
	if err := store.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	reloaded, err := Load(home)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	last, fresh := reloaded.Consumed(thread("t1", 0, 1, 2))
	if fresh {
		t.Fatal("an unchanged thread must not be sent again")
	}
	if last != 2 {
		t.Fatalf("watermark = %d, want 2", last)
	}
	if _, fresh := reloaded.Consumed(thread("t1", 0, 1, 2, 3)); !fresh {
		t.Fatal("a thread with new messages must be read")
	}
}

func TestWatermarkIsPerAdapterAndSpace(t *testing.T) {
	store, _ := Load(t.TempDir())
	consumed := thread("same-id", 0, 5)
	store.Record(consumed, "")
	other := consumed
	other.Source = "cursor"
	if _, fresh := store.Consumed(other); !fresh {
		t.Fatal("the same id from another adapter is a different thread")
	}
	other = consumed
	other.SpaceID = "work"
	if _, fresh := store.Consumed(other); !fresh {
		t.Fatal("the same id in another space is a different thread")
	}
}

func TestSaveIsWrittenAt0600AndOnlyWhenDirty(t *testing.T) {
	home := t.TempDir()
	store, _ := Load(home)
	if err := store.Save(); err != nil {
		t.Fatalf("Save on a clean store: %v", err)
	}
	if _, err := os.Stat(FilePath(home)); !os.IsNotExist(err) {
		t.Fatal("an unchanged store must not create the file")
	}

	store.Record(thread("t1", 0), "r.json")
	if err := store.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	info, err := os.Stat(FilePath(home))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	testutil.ExpectMode(t, info, 0o600)
}

func TestForgetMakesTheThreadReadableAgain(t *testing.T) {
	store, _ := Load(t.TempDir())
	store.Record(thread("t1", 0, 1), "")
	store.Forget("omp", "default", "t1")
	if _, fresh := store.Consumed(thread("t1", 0, 1)); !fresh {
		t.Fatal("Forgot thread must be read again")
	}
}

func TestCorruptStoreIsAnErrorNotASilentReset(t *testing.T) {
	home := t.TempDir()
	path := FilePath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := Load(home); err == nil {
		t.Fatal("a corrupt watermark file must be reported; silently re-consuming every thread is worse")
	}
}

func TestNilStoreIsUsable(t *testing.T) {
	var store *Store
	if _, fresh := store.Consumed(thread("t1", 0)); !fresh {
		t.Fatal("a nil store must skip nothing")
	}
	store.Record(thread("t1", 0), "")
	if err := store.Save(); err != nil {
		t.Fatalf("nil Save: %v", err)
	}
	if store.Len() != 0 {
		t.Fatal("nil store must be empty")
	}
}

func TestRecordAfterReplayWindowTrimKeepsTheUntrimmedLastIndex(t *testing.T) {
	store, err := Load(t.TempDir())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	full := trace.Thread{ID: "long", Source: "claude_code", SpaceID: "default"}
	for i := range 200 {
		full.Messages = append(full.Messages, trace.Message{Index: i, Role: trace.RoleUser, Content: "turn"})
	}
	full.Messages[150] = trace.Message{Index: 150, Role: trace.RoleTool, ToolName: "Bash", IsError: true, Content: "boom"}

	// A tight budget spends itself on the failure and its neighbours; the trimmed
	// thread must still report where the untrimmed thread ended, or the next run
	// re-sends 48 messages the user has already seen.
	window := friction.ReplayWindow(full, 5, 1, 2)
	store.Record(window, "collision.md")

	if last, fresh := store.Consumed(full); last != 199 || fresh {
		t.Fatalf("watermark after a trimmed run = (%d, fresh=%v), want (199, false)", last, fresh)
	}
}

func TestRecordNeverMovesTheWatermarkBackwards(t *testing.T) {
	store, err := Load(t.TempDir())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	store.Record(thread("t1", 0, 1, 2, 3, 4), "")
	store.Record(thread("t1", 0, 1), "")

	if last, fresh := store.Consumed(thread("t1", 0, 1, 2, 3, 4)); last != 4 || fresh {
		t.Fatalf("a later record with fewer messages must not rewind the mark: (%d, fresh=%v)", last, fresh)
	}
}
