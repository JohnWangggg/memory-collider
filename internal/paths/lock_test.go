package paths

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAcquireIsExclusiveUntilRelease(t *testing.T) {
	home := t.TempDir()
	first, err := Acquire(home, time.Second)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	// This process is alive, so the second attempt must refuse rather than take
	// the marker over: two runs interleaved would each undo the other's backup.
	if _, err := Acquire(home, 0); err == nil {
		t.Fatalf("second acquire succeeded while the first was held")
	} else if !strings.Contains(err.Error(), "another collider run owns") {
		t.Fatalf("error = %v, want the owner named", err)
	}
	if err := first.Release(); err != nil {
		t.Fatalf("release: %v", err)
	}
	second, err := Acquire(home, 0)
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	defer second.Release()
}

func TestAcquireReclaimsAMarkerWhoseProcessIsGone(t *testing.T) {
	home := t.TempDir()
	path := RunLockFile(home)
	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// A pid that cannot exist: a crash leaves the marker behind, and the user
	// should not have to know the file's name to run collider again.
	if err := os.WriteFile(path, []byte("999999 2026-01-01T00:00:00Z\n"), filePerm); err != nil {
		t.Fatalf("seed marker: %v", err)
	}
	lock, err := Acquire(home, 0)
	if err != nil {
		t.Fatalf("acquire over debris: %v", err)
	}
	defer lock.Release()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	if !strings.HasPrefix(string(raw), strconv.Itoa(os.Getpid())+" ") {
		t.Fatalf("marker = %q, want this process as the owner", raw)
	}
}

func TestAnUnreadableMarkerIsNotTakenOver(t *testing.T) {
	home := t.TempDir()
	path := RunLockFile(home)
	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// Garbage cannot prove the holder is dead, so the honest answer is to wait.
	if err := os.WriteFile(path, []byte("not-a-pid\n"), filePerm); err != nil {
		t.Fatalf("seed marker: %v", err)
	}
	if _, err := Acquire(home, 20*time.Millisecond); err == nil {
		t.Fatalf("acquire succeeded over an unreadable marker")
	}
}

func TestReleaseOnAZeroLockIsQuiet(t *testing.T) {
	var lock *Lock
	if err := lock.Release(); err != nil {
		t.Fatalf("nil release: %v", err)
	}
	if err := (&Lock{}).Release(); err != nil {
		t.Fatalf("zero release: %v", err)
	}
}
