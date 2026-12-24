//go:build windows

package state

// This file checks whether a process is alive on Windows, through the
// OpenProcess call of golang.org/x/sys/windows, which is pure Go and needs no
// CGO.

import "golang.org/x/sys/windows"

// pidAlive reports whether a process with this PID is running: OpenProcess
// succeeds for a living process, including one of another user, and refuses a
// PID that no longer exists.
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	windows.CloseHandle(handle)
	return true
}
