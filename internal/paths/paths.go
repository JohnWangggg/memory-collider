// Package paths owns the on-disk layout of ~/.memory-collider (设计规格 §5.1).
package paths

import (
	"fmt"
	"os"
	"path/filepath"
)

// EnvHome overrides the Memory Collider home directory. Tests and CI use it.
const EnvHome = "MEMORY_COLLIDER_HOME"

// dirPerm is the 0700 required for the state directory (设计规格 §5.1).
const dirPerm os.FileMode = 0o700

// filePerm is the 0600 required for config, redaction and report files.
const filePerm os.FileMode = 0o600

// Layout lists every directory collider creates under the home.
func Layout() []string {
	return []string{
		"state",
		"cache/upstreams",
		"cache/bases",
		"cache/fetched",
		"cache/stage1",
		"canonical/global",
		"canonical/projects",
		"reports",
		"history",
	}
}

// Home resolves the Memory Collider home: $MEMORY_COLLIDER_HOME, else ~/.memory-collider.
func Home() (string, error) {
	if v := os.Getenv(EnvHome); v != "" {
		return filepath.Abs(v)
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home: %w", err)
	}
	return filepath.Join(userHome, ".memory-collider"), nil
}

// EnsureLayout creates every directory in Layout with 0700.
func EnsureLayout(home string) error {
	if err := os.MkdirAll(home, dirPerm); err != nil {
		return fmt.Errorf("create %s: %w", home, err)
	}
	for _, rel := range Layout() {
		path := filepath.Join(home, filepath.FromSlash(rel))
		if err := os.MkdirAll(path, dirPerm); err != nil {
			return fmt.Errorf("create %s: %w", path, err)
		}
	}
	return nil
}

// ConfigFile is the main config path.
func ConfigFile(home string) string { return filepath.Join(home, "config.yaml") }

// RedactionFile is the L2 custom dictionary path.
func RedactionFile(home string) string { return filepath.Join(home, "redaction.yaml") }

// LockfileFile is the upstream/base lockfile path.
func LockfileFile(home string) string { return filepath.Join(home, "lockfile.json") }

// BindingsFile is the upstream <-> canonical <-> Nowledge Mem binding table.
func BindingsFile(home string) string { return filepath.Join(home, "bindings.yaml") }

// Perm returns the permission bits of path.
func Perm(path string) (os.FileMode, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return info.Mode().Perm(), nil
}
