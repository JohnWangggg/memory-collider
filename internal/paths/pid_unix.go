//go:build !windows

package paths

import (
	"errors"
	"syscall"
)

// pidAlive reports whether pid is still running.
//
// Signal 0 performs the permission and existence checks without delivering
// anything, which is the portable Unix way to ask "is this process there". EPERM
// means the process exists but belongs to another user: it is alive, and its lock
// must not be stolen.
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
