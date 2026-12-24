//go:build !darwin && !windows && !linux

package ospack

// This file covers the platforms the pack does not automate: every operation
// answers with a clear tool error instead of running anything.

const (
	hasApplescript = false
	hasPowerShell  = false
	hasShellScript = false
	hasNotify      = false
)

func openURLArgs(string) (string, []string, bool) { return "", nil, false }

func scriptArgs(string, string) (string, []string, bool) { return "", nil, false }

func notifyArgs(string, string) (string, []string, bool) { return "", nil, false }
