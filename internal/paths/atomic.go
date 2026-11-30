package paths

import (
	"fmt"
	"os"
	"path/filepath"
)

// WriteFile replaces path with data in one step: a reader that arrives mid-write
// sees the old bytes or the new ones, never a half file. The temp file is created
// in the destination directory (a rename across filesystems is not atomic), the
// bytes are fsynced before the rename, and the mode is set before the file
// becomes visible.
//
// perm applies to the final file. Pass the mode the caller wants the file to
// have once it is in place; 0600 for state, 0755 for scripts a skill ships.
func WriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".memory-collider-*")
	if err != nil {
		return fmt.Errorf("create temp beside %s: %w", path, err)
	}
	name := tmp.Name()
	defer os.Remove(name) // no-op once the rename succeeded
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write %s: %w", name, err)
	}
	// Sync before the rename: without it a crash can leave the target pointing at
	// bytes the filesystem never committed.
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("sync %s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close %s: %w", name, err)
	}
	if err := os.Chmod(name, perm); err != nil {
		return fmt.Errorf("chmod %s: %w", name, err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("rename %s: %w", name, err)
	}
	return nil
}

// WriteSecretFile writes 0600 data through WriteFile. Config, dictionaries and
// reports go through here so a reader never observes a truncated one.
func WriteSecretFile(path string, data []byte) error {
	return WriteFile(path, data, filePerm)
}
