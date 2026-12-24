//go:build !windows

package repo

import "os/exec"

func hideConsole(*exec.Cmd) {}
