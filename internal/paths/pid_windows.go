//go:build windows

package paths

import "syscall"

// pidAlive reports whether pid is still running.
//
// On Windows the portable answer available without a new dependency is the
// process handle: opening with PROCESS_QUERY_LIMITED_INFORMATION fails once the
// process is gone. A process we are not allowed to open is treated as gone —
// Windows returns ERROR_ACCESS_DENIED for exited pids too, so the alternative
// would be a lock nothing can ever clear.
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	const processQueryLimitedInformation = 0x1000
	handle, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return false
	}
	syscall.CloseHandle(handle)
	return true
}
