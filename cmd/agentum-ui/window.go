package main

// This file decides how the interface opens: a private app window by default —
// a Chromium-family browser with a fresh temporary profile that never touches
// the user's browser data and is removed when the run ends — and the plain
// system browser when -browser is given or no app-window browser is installed.
// Failures are notices, never fatal: the URL is printed anyway.

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"

	"agentum/internal/appwindow"
)

// newWindowProfile makes the fresh private profile one app window runs with,
// after sweeping the profiles the runs that were killed left behind. It
// returns nil when the profile cannot be made, and the caller falls back to
// the system browser.
func newWindowProfile(out io.Writer) *appwindow.Profile {
	appwindow.CleanOld(os.TempDir(), appwindow.OrphanMaxAge)
	profile, err := appwindow.NewProfile()
	if err != nil {
		fmt.Fprintln(out, "Профиль окна:", err)
		return nil
	}
	return profile
}

// pickWindow reports whether the interface opens in the private app window:
// not in browser mode, with a fresh profile, and when a Chromium-family
// browser is installed.
func pickWindow(browserMode bool, profile *appwindow.Profile, browser appwindow.Browser) bool {
	return !browserMode && profile != nil && browser.Found()
}

// closeWindow ends the app window and then removes its profile: the browser
// must be gone before its files are deleted, and a window left open after the
// run would only show a dead page. Calling it twice is safe.
func closeWindow(cmd *exec.Cmd, profile *appwindow.Profile) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
	_ = profile.Remove()
}

// openInterface opens the interface address the way the run asks and returns
// the cleanup that ends the window and removes the private profile. In browser
// mode the cleanup does nothing. A failure to open anything is a notice on
// out, never an error: the address is printed either way.
func openInterface(out io.Writer, url string, browserMode bool) func() {
	browser := appwindow.Find(runtime.GOOS)
	var profile *appwindow.Profile
	if !browserMode {
		profile = newWindowProfile(out)
	}
	if pickWindow(browserMode, profile, browser) {
		cmd, err := appwindow.Open(browser, url, profile.Dir)
		if err == nil {
			fmt.Fprintln(out, "Окно: приватное (", browser.Name, "; закроется вместе с программой)")
			return func() { closeWindow(cmd, profile) }
		}
		fmt.Fprintln(out, "Окно не открылось:", err)
	} else if profile != nil {
		fmt.Fprintln(out, "Chromium-браузер не найден — открываю в системном браузере")
	}
	if profile != nil {
		_ = profile.Remove()
	}
	if err := openBrowser(url); err != nil {
		fmt.Fprintln(out, "Браузер не открылся:", err)
	}
	return func() {}
}
