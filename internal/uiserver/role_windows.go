package uiserver

import (
	"os/exec"
	"syscall"
)

func init() {
	hideRoleWindow = func(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }
}
