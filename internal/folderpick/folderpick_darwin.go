//go:build darwin

package folderpick

import (
	"os/exec"
	"strings"
)

// PickFolder opens the standard macOS folder chooser and returns the chosen
// directory as an absolute path. It returns an empty path when the user
// cancels. The chooser is osascript's "choose folder", a built-in dialog that
// needs no extra permission and works whether the interface runs in the native
// window or in a browser.
func PickFolder() (string, error) {
	cmd := exec.Command("osascript", "-e",
		`POSIX path of (choose folder with prompt "Выберите папку проекта")`)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	return ParseChoice(string(out), stderr.String(), err != nil)
}
