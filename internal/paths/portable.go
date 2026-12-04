package paths

import (
	posixpath "path"
	"path/filepath"
	"strings"
)

// IsAbs reports whether path is absolute in either host form. Trace and state
// files can cross machines: a POSIX session log read on Windows still carries
// POSIX absolute directories, and a Windows trace read elsewhere carries drive
// or UNC paths. filepath.IsAbs alone would erase the ones foreign to the host.
func IsAbs(path string) bool {
	if filepath.IsAbs(path) || strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\\`) {
		return true
	}
	return len(path) >= 3 && isAlpha(path[0]) && path[1] == ':' && (path[2] == '/' || path[2] == '\\')
}

// Clean normalizes a path without rewriting the separator family it came from.
// In particular POSIX absolute paths stay slash-rooted when a Windows host reads
// a POSIX trace; filepath.Clean would turn them into a different Windows-looking
// project key and privacy confirmations would no longer match.
func Clean(path string) string {
	if strings.HasPrefix(path, "/") {
		return posixpath.Clean(path)
	}
	return filepath.Clean(path)
}

func isAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}
