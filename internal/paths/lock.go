// Package paths owns the on-disk layout of ~/.memory-collider (设计规格 §5.1).
package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// RunLockFile is the marker that says one collider run is writing the home right now.
// Two runs interleaved would each back up the other's half-written file and then
// roll back to a state that never existed.
func RunLockFile(home string) string { return filepath.Join(home, "state", "run.lock") }

// Lock is a held run lock. Release removes the marker; the zero value is a no-op
// so a caller can defer it without a branch.
type Lock struct{ path string }

// Acquire takes the run lock, waiting up to wait for the holder to finish.
//
// The marker is created with O_EXCL, not flock: flock does not exist on Windows
// without a new dependency, and the lock has to behave the same on all three
// platforms this binary ships for. A marker whose process is gone is stale and is
// taken over — otherwise one crash would require the user to find and delete a
// file before collider could run again.
func Acquire(home string, wait time.Duration) (*Lock, error) {
	path := RunLockFile(home)
	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		return nil, fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	deadline := time.Now().Add(wait)
	for {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, filePerm)
		if err == nil {
			_, writeErr := fmt.Fprintf(file, "%d %s\n", os.Getpid(), time.Now().UTC().Format(time.RFC3339))
			closeErr := file.Close()
			if writeErr != nil {
				os.Remove(path)
				return nil, fmt.Errorf("write %s: %w", path, writeErr)
			}
			if closeErr != nil {
				os.Remove(path)
				return nil, fmt.Errorf("close %s: %w", path, closeErr)
			}
			return &Lock{path: path}, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("create %s: %w", path, err)
		}
		owner, started := readLock(path)
		if owner > 0 && !pidAlive(owner) {
			// The holder is gone: this marker is debris, not a held lock.
			os.Remove(path)
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("another collider run owns %s (pid %d, since %s); wait for it or remove the file if that process is gone",
				path, owner, started)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Release drops the marker. A lock that was never taken is not an error, so a
// deferred Release on an error path stays quiet.
func (l *Lock) Release() error {
	if l == nil || l.path == "" {
		return nil
	}
	if err := os.Remove(l.path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// readLock returns the pid and start stamp of the current holder, or 0 when the
// file is missing or unreadable — an unreadable marker is not evidence of a live
// process, but it is also not proof of a dead one, so the caller keeps waiting.
func readLock(path string) (int, string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, ""
	}
	fields := strings.Fields(string(raw))
	if len(fields) == 0 {
		return 0, ""
	}
	pid, err := strconv.Atoi(fields[0])
	if err != nil || pid <= 0 {
		return 0, ""
	}
	if len(fields) > 1 {
		return pid, fields[1]
	}
	return pid, ""
}
