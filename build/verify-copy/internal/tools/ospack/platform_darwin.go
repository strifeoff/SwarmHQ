//go:build darwin

package ospack

// This file maps the operations of the pack to the macOS commands: the system
// handler "open", the AppleScript runner "osascript", and notifications through
// AppleScript as well.

import (
	"fmt"
	"strings"
)

// Platform support: macOS carries AppleScript and notifications.
const (
	hasApplescript = true
	hasPowerShell  = false
	hasShellScript = false
	hasNotify      = true
)

// openURLArgs returns the macOS command that opens an address with the system
// handler. The address is validated by the tool before this is called.
func openURLArgs(raw string) (string, []string, bool) {
	return "open", []string{raw}, true
}

// scriptArgs maps a script to the osascript invocation. The script is passed
// as one argument, so no shell ever interprets it.
func scriptArgs(kind, script string) (string, []string, bool) {
	if kind != "applescript" {
		return "", nil, false
	}
	return "osascript", []string{"-e", script}, true
}

// notifyArgs maps a notification to an AppleScript display command. The texts
// are flattened to one line and quoted the AppleScript way.
func notifyArgs(title, body string) (string, []string, bool) {
	script := fmt.Sprintf("display notification %s with title %s",
		appleScriptString(body), appleScriptString(title))
	return "osascript", []string{"-e", script}, true
}

// appleScriptString quotes one text as an AppleScript string literal: newlines
// become spaces, quotes and backslashes are escaped.
func appleScriptString(text string) string {
	text = strings.NewReplacer("\r", " ", "\n", " ").Replace(text)
	escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(text)
	return `"` + escaped + `"`
}
