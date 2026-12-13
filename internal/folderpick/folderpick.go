// Package folderpick opens the system folder chooser so the interface can ask
// the user for a project directory instead of them typing the path. On macOS
// the chooser is the standard open panel, driven through osascript's "choose
// folder" — the same dialog Finder uses, which needs no extra permission.
// Elsewhere the picker reports that it is unavailable and the interface keeps
// its manual path field.
package folderpick

import (
	"errors"
	"strings"
)

// ErrUnsupported is returned on a platform without a folder chooser; the
// caller falls back to the manual path field.
var ErrUnsupported = errors.New("системный выбор папки доступен только на macOS; введите путь вручную")

// ParseChoice turns the outcome of a chooser command into a directory path.
// stdout carries the chosen path on success. When the chooser failed, a
// cancellation — the user closed it without picking anything — is reported as
// an empty path and no error, so the caller can tell "nothing chosen" apart
// from a real failure; any other failure is returned as an error.
func ParseChoice(stdout, stderr string, failed bool) (string, error) {
	if failed {
		if isCancellation(stderr) {
			return "", nil
		}
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = "не удалось открыть выбор папки"
		}
		return "", errors.New(msg)
	}
	return strings.TrimSpace(stdout), nil
}

// isCancellation reports whether the chooser's error text is the user giving
// up: osascript marks a cancelled "choose folder" with the Apple event error
// -128 ("User canceled").
func isCancellation(stderr string) bool {
	return strings.Contains(stderr, "-128") ||
		strings.Contains(strings.ToLower(stderr), "user canceled")
}
