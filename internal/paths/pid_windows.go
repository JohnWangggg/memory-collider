//go:build windows

package paths

import "syscall"

// pidAlive reports whether pid is still running.
//
// On Windows the portable answer available without a new dependency is the
// process handle: opening with PROCESS_QUERY_LIMITED_INFORMATION fails once the
// process is gone. ERROR_ACCESS_DENIED means the process exists but belongs to a
// more protected context: it is alive, and its lock must not be stolen.
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	const processQueryLimitedInformation = 0x1000
	handle, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return err == syscall.ERROR_ACCESS_DENIED
	}
	syscall.CloseHandle(handle)
	return true
}
