package main

// This file opens the interface in the browser of the machine it runs on: the
// fallback of the private app window, used when -browser is given or no
// Chromium-family browser is installed. A failure is never fatal: the URL is
// printed anyway, so the page can be opened by hand.

import (
	"os/exec"
	"runtime"
)

// browserCommand maps a URL to the opener of one platform.
func browserCommand(goos, url string) (string, []string) {
	switch goos {
	case "darwin":
		return "open", []string{url}
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", url}
	default:
		return "xdg-open", []string{url}
	}
}

// openBrowser starts the opener of the current platform and returns its start
// error, which the caller reports as a notice instead of failing the run.
func openBrowser(url string) error {
	name, args := browserCommand(runtime.GOOS, url)
	cmd := exec.Command(name, args...)
	// The opener says nothing useful to us; keep its output out of the terminal.
	cmd.Stdout = nil
	cmd.Stderr = nil
	return cmd.Start()
}
