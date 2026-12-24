//go:build !windows

package main

// This file replaces the process on the unix-like platforms: syscall.Exec
// swaps the program image in place, keeping the PID, the terminal, and every
// open handle. It needs no CGO.

import "syscall"

// restartProcess replaces this process with the given program: argv leads,
// env is the environment of the new image. It returns only on failure.
func restartProcess(name string, argv, env []string) error {
	return syscall.Exec(name, argv, env)
}
