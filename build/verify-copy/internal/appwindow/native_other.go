//go:build !darwin

package appwindow

// This file is the answer of every platform that is not macOS: the native
// Apple window lives there alone, and everywhere else the run falls through
// to the app window or the system browser.

import "errors"

// NativeSupported reports whether the native Apple window can run. Off macOS
// the answer is always no.
func NativeSupported() bool { return false }

// OpenNative always fails off macOS; the caller falls through.
func OpenNative(string) error {
	return errors.New("appwindow: нативное окно доступно только на macOS")
}

// TerminateNative does nothing off macOS: there is no window to end.
func TerminateNative() {}
