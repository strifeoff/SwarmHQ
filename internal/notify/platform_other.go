//go:build !darwin && !windows && !linux

package notify

// This file covers the platforms without a notification command: every call
// answers that nothing can run, and the notifier stays silent.

// notifyArgs reports that the platform has no notification command.
func notifyArgs(string, string) (string, []string, bool) { return "", nil, false }

// soundArgs reports that the platform has no sound player.
func soundArgs(string) (string, []string, bool) { return "", nil, false }
