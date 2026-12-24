//go:build linux

package ospack

// This file maps the operations of the pack to the Linux commands: "xdg-open"
// for links, "sh -c" for scripts, and "notify-send" for notifications.

const (
	// Platform support: Linux carries shell scripts and, with notify-send,
	// notifications.
	hasApplescript = false
	hasPowerShell  = false
	hasShellScript = true
	hasNotify      = true
)

// openURLArgs returns the Linux command that opens an address with the system
// handler. The address is validated by the tool before this is called.
func openURLArgs(raw string) (string, []string, bool) {
	return "xdg-open", []string{raw}, true
}

// scriptArgs maps a script to the shell invocation. The script is one argument
// of sh, so its own quoting stays the script's business.
func scriptArgs(kind, script string) (string, []string, bool) {
	if kind != "shell" {
		return "", nil, false
	}
	return "sh", []string{"-c", script}, true
}

// notifyArgs maps a notification to notify-send; the tool checks that the
// program exists before running it.
func notifyArgs(title, body string) (string, []string, bool) {
	return "notify-send", []string{title, body}, true
}
