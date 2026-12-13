// Package selfdev enforces the guard mode of a self-development run: the
// specification that lets the agent edit its own repository may not run with
// commands auto-approved, and its workspace must be a git repository, so
// every change has a committed state to return to.
package selfdev

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Notice is printed when a self-development run starts.
const Notice = "Контур саморазработки: подтверждения команд обязательны"

// ErrYes describes the refusal of the -yes flag in this mode.
var ErrYes = errors.New("спецификация self_dev несовместима с флагом -yes: подтверждения команд обязательны (предохранитель описан в README, раздел «Саморазработка»)")

// Check refuses a self-development run under the guard rules. When enabled is
// false every check passes. The -yes flag (autoApprove) is always refused;
// without a .git directory in the workspace root the run is refused too,
// unless noGitCheck bypasses the check for the tests.
func Check(enabled, autoApprove, noGitCheck bool, workspaceRoot string) error {
	if !enabled {
		return nil
	}
	if autoApprove {
		return ErrYes
	}
	if noGitCheck {
		return nil
	}
	if workspaceRoot == "" {
		return nil
	}
	if info, err := os.Stat(filepath.Join(workspaceRoot, ".git")); err != nil || !info.IsDir() {
		return fmt.Errorf("корень рабочей области %s не является git-репозиторием: сначала git init и коммит (обход проверки для тестов: -no-git-check)", workspaceRoot)
	}
	return nil
}
