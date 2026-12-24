//go:build !windows

package state

// This file checks whether a process is alive on the platforms where the
// kernel answers signal 0 without delivering it. It needs no CGO.

import "syscall"

// pidAlive reports whether a process with this PID is running: signal 0 is
// never delivered, so the answer only says whether the process exists. A PID
// of a process of another user still counts as alive.
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
