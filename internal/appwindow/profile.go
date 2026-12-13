package appwindow

// This file holds the lifecycle of the app window: the command line that opens
// it and the temporary profile it runs on. The profile is what keeps the window
// private — it never sees the user's browser history, cookies, or extensions —
// and it is removed when the run ends.

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ProfilePrefix marks the profile directories an app window runs with; the
// sweep at the start only ever touches names carrying it.
const ProfilePrefix = "agentum-profile-"

// OrphanMaxAge is how long an orphaned profile directory may live before the
// sweep of the next start removes it. A run killed with SIGKILL cannot delete
// its own profile, so this is what collects those.
const OrphanMaxAge = 24 * time.Hour

// Profile is the temporary browser profile one app window runs with. The zero
// Profile, and a removed one, are safe to remove again.
type Profile struct {
	Dir string
}

// NewProfile makes a fresh profile directory in the system temporary folder.
// Every window gets one of its own, so no two runs share state.
func NewProfile() (*Profile, error) {
	dir, err := os.MkdirTemp("", ProfilePrefix)
	if err != nil {
		return nil, fmt.Errorf("appwindow: профиль: %w", err)
	}
	return &Profile{Dir: dir}, nil
}

// Remove deletes the profile directory. A profile that is already gone is not
// an error, so the deferred cleanup can run on every exit path.
func (p *Profile) Remove() error {
	if p == nil || p.Dir == "" {
		return nil
	}
	dir := p.Dir
	p.Dir = ""
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("appwindow: удаление профиля: %w", err)
	}
	return nil
}

// CleanOld removes the profile directories of base that are older than maxAge
// and returns how many it took away. A run that was killed left its profile
// behind; the next start sweeps them, so they never pile up.
func CleanOld(base string, maxAge time.Duration) int {
	entries, err := os.ReadDir(base)
	if err != nil {
		return 0
	}
	deadline := time.Now().Add(-maxAge)
	removed := 0
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), ProfilePrefix) {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.ModTime().After(deadline) {
			continue
		}
		if os.RemoveAll(filepath.Join(base, entry.Name())) == nil {
			removed++
		}
	}
	return removed
}

// appFlags are the switches that keep a fresh profile from raising first-run
// dialogs, the default-browser question, or the "the browser did not shut down
// correctly" bubble after a killed run. The set is deliberately small: every
// extra switch is a chance to break something the window needs.
var appFlags = []string{
	"--no-first-run",
	"--no-default-browser-check",
	"--disable-session-crashed-bubble",
	"--disable-features=Translate",
}

// Command builds the command line of one app window: the address, the profile
// of its own, and the flags above. It is a pure function so the argument list
// can be checked without starting a browser.
func Command(b Browser, url, profileDir string) (string, []string) {
	args := []string{"--app=" + url, "--user-data-dir=" + profileDir}
	args = append(args, appFlags...)
	return b.Path, args
}

// Open starts the app window and returns the process behind it, so the caller
// can end the window when the run ends: a window left open after the run
// would only show a dead page, and its profile files must not be deleted
// while the browser still runs. The start error is reported like the notice
// of a window that will not open: it costs nothing but the convenience.
func Open(b Browser, url, profileDir string) (*exec.Cmd, error) {
	name, args := Command(b, url, profileDir)
	cmd := exec.Command(name, args...)
	// The browser says nothing useful here; keep its output out of the terminal.
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}
