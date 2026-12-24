//go:build windows

package mcp

import "syscall"

// osSignalZero is the signal that only asks whether a process exists. On Windows
// the value is never delivered, so any signal number works for the check.
const osSignalZero = syscall.Signal(0)
