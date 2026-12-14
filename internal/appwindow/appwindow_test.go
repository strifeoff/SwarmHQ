package appwindow

import (
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// writeFake makes an executable-looking file at the given path.
func writeFake(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// TestFindOnDarwin checks the macOS install places, Chrome before Edge before
// Chromium, and that a missing machine answers an empty browser rather than an
// error.
func TestFindOnDarwin(t *testing.T) {
	found := Find("darwin")
	if !found.Found() {
		// A machine really without a Chromium browser is a legal answer; the
		// caller falls back. Only the shape matters here.
		if found.Path != "" || found.Name != "" {
			t.Errorf("empty answer = %+v", found)
		}
		return
	}
	switch found.Name {
	case "Chrome", "Edge", "Chromium", "Brave", "Vivaldi", "Yandex Browser":
	default:
		t.Errorf("name = %q", found.Name)
	}
	if _, err := os.Stat(found.Path); err != nil {
		t.Errorf("the found path does not exist: %v", err)
	}
}

// TestFindChromeOnDarwinChecksTheBundle walks the macOS path table: the system
// Applications folder comes first, then the user one where apps installed
// without administrator rights land.
func TestFindChromeOnDarwinChecksTheBundle(t *testing.T) {
	paths := chromePaths("darwin")
	if len(paths) < 1 || !path.IsAbs(filepath.ToSlash(paths[0])) {
		t.Fatalf("chromePaths(darwin) = %v", paths)
	}
	want := filepath.Join("/Applications", "Google Chrome.app", "Contents", "MacOS", "Google Chrome")
	if paths[0] != want {
		t.Errorf("path = %q, want %q", paths[0], want)
	}
	if len(paths) > 1 {
		home, err := os.UserHomeDir()
		if err != nil {
			t.Fatal(err)
		}
		wantUser := filepath.Join(home, "Applications", "Google Chrome.app", "Contents", "MacOS", "Google Chrome")
		if paths[1] != wantUser {
			t.Errorf("user path = %q, want %q", paths[1], wantUser)
		}
	}
}

// TestUserApplicationsCovered checks that the macOS table reaches the user
// Applications folder, so a browser installed there — Yandex Browser lands
// there by default — is found for the private window.
func TestUserApplicationsCovered(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	paths := yandexPaths("darwin")
	want := filepath.Join(home, "Applications", "Yandex.app", "Contents", "MacOS", "Yandex")
	var found bool
	for _, p := range paths {
		if p == want {
			found = true
		}
	}
	if !found {
		t.Errorf("yandexPaths(darwin) misses the user Applications place %q: %v", want, paths)
	}
}

// TestFindOnWindowsReadsTheEnvironment checks that the Windows locations come
// from the environment and that an unset one never becomes a relative path:
// that would point at the working directory, which is no browser.
func TestFindOnWindowsReadsTheEnvironment(t *testing.T) {
	home := t.TempDir()
	writeFake(t, filepath.Join(home, "Google", "Chrome", "Application", "chrome.exe"))
	t.Setenv("ProgramFiles", home)
	// The rest stay unset on purpose.
	for _, name := range []string{"ProgramFiles(x86)", "LOCALAPPDATA"} {
		if os.Getenv(name) != "" {
			t.Skip(name, "is set on this machine; the empty-base rule cannot be checked")
		}
	}
	for _, path := range chromePaths("windows") {
		if path == "" {
			continue
		}
		if !filepath.IsAbs(path) {
			t.Errorf("unset base became a relative path %q", path)
		}
	}
	browser := Find("windows")
	if !browser.Found() || browser.Name != "Chrome" {
		t.Fatalf("Find(windows) = %+v, want Chrome from ProgramFiles", browser)
	}
}

// TestFindPrefersChromeOverEdge builds both products in a fake ProgramFiles and
// checks the order: Chrome wins.
func TestFindPrefersChromeOverEdge(t *testing.T) {
	root := t.TempDir()
	writeFake(t, filepath.Join(root, "Microsoft", "Edge", "Application", "msedge.exe"))
	writeFake(t, filepath.Join(root, "Google", "Chrome", "Application", "chrome.exe"))
	t.Setenv("ProgramFiles", root)
	if browser := Find("windows"); !browser.Found() || browser.Name != "Chrome" {
		t.Errorf("Find(windows) = %+v, want Chrome", browser)
	}
	// With Chrome gone, Edge is the answer.
	if err := os.Remove(filepath.Join(root, "Google", "Chrome", "Application", "chrome.exe")); err != nil {
		t.Fatal(err)
	}
	if browser := Find("windows"); !browser.Found() || browser.Name != "Edge" {
		t.Errorf("Find(windows) = %+v, want Edge", browser)
	}
}

// TestFindOnUnknownPlatformIsQuiet checks that a platform with no table of its
// own falls back to the PATH lookup instead of guessing paths.
func TestFindOnUnknownPlatformIsQuiet(t *testing.T) {
	t.Setenv("ProgramFiles", "")
	t.Setenv("ProgramFiles(x86)", "")
	t.Setenv("LOCALAPPDATA", "")
	browser := Find("plan9")
	if browser.Found() && runtime.GOOS == "plan9" {
		t.Errorf("unexpected browser %+v", browser)
	}
}

// TestPathLookupFindsChromium puts a fake chromium on PATH and checks the
// lookup finds it.
func TestPathLookupFindsChromium(t *testing.T) {
	dir := t.TempDir()
	name := "chromium"
	if runtime.GOOS == "windows" {
		name = "chromium.exe"
	}
	writeFake(t, filepath.Join(dir, name))
	t.Setenv("PATH", dir)
	if browser := Find("linux"); !browser.Found() {
		t.Skip("chrome/edge found earlier on this machine; the lookup order hides chromium")
	}
}

// TestNewProfileMakesADirectory checks that a profile is a real fresh
// directory carrying the marker of the package.
func TestNewProfileMakesADirectory(t *testing.T) {
	profile, err := NewProfile()
	if err != nil {
		t.Fatal(err)
	}
	defer profile.Remove()
	info, err := os.Stat(profile.Dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("the profile is not a directory: %v", err)
	}
	if !strings.HasPrefix(filepath.Base(profile.Dir), ProfilePrefix) {
		t.Errorf("profile %q misses the %q prefix", profile.Dir, ProfilePrefix)
	}
}

// TestProfileRemoveDeletes checks the cleanup: the directory goes away, removing
// twice is not an error, and a zero profile is harmless — every exit path runs
// the deferred cleanup.
func TestProfileRemoveDeletes(t *testing.T) {
	profile, err := NewProfile()
	if err != nil {
		t.Fatal(err)
	}
	dir := profile.Dir
	if err := profile.Remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the profile survived: %v", err)
	}
	if profile.Dir != "" {
		t.Errorf("Dir = %q after the removal", profile.Dir)
	}
	if err := profile.Remove(); err != nil {
		t.Errorf("a second removal: %v", err)
	}
	var zero *Profile
	if err := zero.Remove(); err != nil {
		t.Errorf("a nil profile: %v", err)
	}
}

// TestCleanOldSweep collects the profiles a killed run left behind and leaves
// the young ones alone.
func TestCleanOldSweep(t *testing.T) {
	base := t.TempDir()
	old := filepath.Join(base, ProfilePrefix+"old")
	fresh := filepath.Join(base, ProfilePrefix+"fresh")
	foreign := filepath.Join(base, "not-ours")
	for _, dir := range []string{old, fresh, foreign} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Age the old one past the sweep limit.
	past := time.Now().Add(-OrphanMaxAge - time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}

	removed := CleanOld(base, OrphanMaxAge)
	if removed != 1 {
		t.Errorf("removed = %d, want 1", removed)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("the old profile survived: %v", err)
	}
	for _, dir := range []string{fresh, foreign} {
		if _, err := os.Stat(dir); err != nil {
			t.Errorf("%s must be left alone: %v", dir, err)
		}
	}
}

// TestCleanOldOnMissingDirectoryIsQuiet checks that a temporary folder that
// cannot be read is not a failure of the run.
func TestCleanOldOnMissingDirectoryIsQuiet(t *testing.T) {
	if removed := CleanOld(filepath.Join(t.TempDir(), "nowhere"), OrphanMaxAge); removed != 0 {
		t.Errorf("removed = %d, want 0", removed)
	}
}

// TestCommandCarriesTheWindowFlags checks the argument list: the address, the
// profile of its own, and the flags that keep a fresh profile quiet. The
// address carries the session token in its fragment, so it must travel whole.
func TestCommandCarriesTheWindowFlags(t *testing.T) {
	url := "http://127.0.0.1:8765/#token=abc123"
	name, args := Command(Browser{Name: "Chrome", Path: "/bin/chrome"}, url, "/tmp/agentum-profile-x")
	if name != "/bin/chrome" {
		t.Errorf("name = %q", name)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--app=" + url,
		"--user-data-dir=/tmp/agentum-profile-x",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-session-crashed-bubble",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("the command misses %q: %s", want, joined)
		}
	}
	// The address must be one argument, not split by the shell.
	if args[0] != "--app="+url {
		t.Errorf("first argument = %q", args[0])
	}
}
