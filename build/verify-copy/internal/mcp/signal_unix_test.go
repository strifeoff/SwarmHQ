//go:build !windows

package mcp

import "syscall"

// osSignalZero is the signal that only asks whether a process exists.
const osSignalZero = syscall.Signal(0)
