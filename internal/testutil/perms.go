// Package testutil holds assertions shared by tests across packages.
package testutil

import (
	"io/fs"
	"os"
	"runtime"
	"testing"
)

// ExpectMode asserts POSIX permission bits where POSIX permission bits exist.
// Windows reports synthetic modes (usually 0666/0777) because NTFS access is
// ACL-based rather than chmod-based, so the assertion itself is meaningless
// there; the rest of the test still runs and verifies the file's content and
// behavior.
func ExpectMode(t testing.TB, info fs.FileInfo, want os.FileMode) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	ExpectPermValue(t, info.Mode().Perm(), want)
}

// ExpectPermValue is ExpectMode for a permission value the test already read.
func ExpectPermValue(t testing.TB, got, want os.FileMode) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	if got != want {
		t.Fatalf("perm = %#o, want %#o", got, want)
	}
}
