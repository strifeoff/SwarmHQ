//go:build !windows

package mcp

import (
	"os/exec"
	"syscall"
)

// prepare puts the subprocess in its own process group, so that the whole tree a
// server spawns can be removed together with it when it is stopped.
func prepare(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
