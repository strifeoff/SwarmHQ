//go:build windows

package main

// This file restarts the process on Windows, where there is no in-place
// exec: the new process is spawned with the same console and standard
// streams, and this one ends right after.

import (
	"os"
	"os/exec"
)

// restartProcess spawns the new process; the caller ends this one right
// after, so the terminal keeps belonging to the child.
func restartProcess(name string, argv, env []string) error {
	cmd := exec.Command(name, argv[1:]...)
	cmd.Env = env
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Start()
}
