// Package appwindow opens the interface in an application window instead of a
// browser tab. The window is the browser engine of the machine driven without
// its own chrome — no tabs, no address bar, no bookmarks — which is what makes
// the interface behave like a program. Only Chromium-family browsers are
// supported: they carry both the app-window mode and the per-window profile
// switch, so the window runs on a profile of its own that is removed when the
// run ends and nothing of the user's browser is touched.
package appwindow

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// terminateHook is the cleanup the run registers to run when the native window
// closes or the application quits: terminate: calls exit() right after it, so
// the deferred cleanup of the run never gets the chance — the hook does the
// fast part instead.
var terminateHook atomic.Value // holds func()

// SetTerminateHook registers the cleanup run when the native window closes or
// the application quits, before the process exits. It is called at most once,
// on the main thread, and is expected to finish quickly; a hook that cannot is
// abandoned after two seconds so the exit never hangs on it. Off macOS no
// window exists, so the hook is never run — the registration is harmless and
// keeps one API for every platform.
func SetTerminateHook(fn func()) {
	if fn == nil {
		return
	}
	terminateHook.Store(fn)
}

// runTerminateHook runs the registered cleanup under the two second bound and
// reports whether it finished in time. It is the fast path the native window
// takes before the process exits.
func runTerminateHook() bool {
	hook, ok := terminateHook.Load().(func())
	if !ok || hook == nil {
		return true
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		hook()
	}()
	select {
	case <-done:
		return true
	case <-time.After(2 * time.Second):
		return false
	}
}

// Browser is a Chromium-family browser found on the machine.
type Browser struct {
	// Name is the product as a terminal line names it: "Chrome", "Edge",
	// "Chromium", "Brave", "Vivaldi", or "Yandex Browser".
	Name string
	// Path is the executable the window is started from.
	Path string
}

// Found reports whether a browser was found. A Browser without a path is the
// answer a machine without one gets, and it is not an error.
func (b Browser) Found() bool { return b.Path != "" }

// String names the browser for a terminal line.
func (b Browser) String() string {
	if b.Name == "" {
		return "браузер"
	}
	return b.Name
}

// family is one product and the places it may live.
type family struct {
	name string
	// paths lists the usual absolute install places on one platform.
	paths func(goos string) []string
	// inPath lists the command names looked up in PATH.
	inPath []string
}

// families are the products looked for, in the order they are tried: Chrome
// first, then Edge, Chromium, Brave, Vivaldi, and Yandex Browser. Any of them
// carries the app-window mode and the per-window profile switch.
var families = []family{
	{name: "Chrome", paths: chromePaths, inPath: []string{"google-chrome", "google-chrome-stable", "chrome"}},
	{name: "Edge", paths: edgePaths, inPath: []string{"microsoft-edge", "microsoft-edge-stable", "msedge"}},
	{name: "Chromium", paths: chromiumPaths, inPath: []string{"chromium", "chromium-browser"}},
	{name: "Brave", paths: bravePaths, inPath: []string{"brave", "brave-browser"}},
	{name: "Vivaldi", paths: vivaldiPaths, inPath: []string{"vivaldi"}},
	{name: "Yandex Browser", paths: yandexPaths, inPath: nil},
}

// Find looks for a Chromium-family browser on one platform. goos is given
// rather than taken from the runtime so a test can ask about another platform.
// The answer is an empty Browser when the machine has none.
func Find(goos string) Browser {
	for _, fam := range families {
		for _, path := range fam.paths(goos) {
			if path == "" {
				continue
			}
			if info, err := os.Stat(path); err == nil && !info.IsDir() {
				return Browser{Name: fam.name, Path: path}
			}
		}
		for _, name := range fam.inPath {
			if path, err := exec.LookPath(name); err == nil {
				return Browser{Name: fam.name, Path: path}
			}
		}
	}
	return Browser{}
}

// chromePaths lists the usual install places of Chrome.
func chromePaths(goos string) []string {
	switch goos {
	case "darwin":
		return macApp("Google Chrome", "Google Chrome")
	case "windows":
		return []string{
			joinWin(winEnv("ProgramFiles"), "Google", "Chrome", "Application", "chrome.exe"),
			joinWin(winEnv("ProgramFiles(x86)"), "Google", "Chrome", "Application", "chrome.exe"),
			joinWin(winEnv("LOCALAPPDATA"), "Google", "Chrome", "Application", "chrome.exe"),
		}
	default:
		return []string{"/usr/bin/google-chrome", "/usr/bin/google-chrome-stable", "/opt/google/chrome/chrome"}
	}
}

// edgePaths lists the usual install places of Edge.
func edgePaths(goos string) []string {
	switch goos {
	case "darwin":
		return macApp("Microsoft Edge", "Microsoft Edge")
	case "windows":
		return []string{
			joinWin(winEnv("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe"),
			joinWin(winEnv("ProgramFiles"), "Microsoft", "Edge", "Application", "msedge.exe"),
			joinWin(winEnv("LOCALAPPDATA"), "Microsoft", "Edge", "Application", "msedge.exe"),
		}
	default:
		return []string{"/usr/bin/microsoft-edge", "/usr/bin/microsoft-edge-stable", "/opt/microsoft/msedge/msedge"}
	}
}

// chromiumPaths lists the usual install places of Chromium.
func chromiumPaths(goos string) []string {
	switch goos {
	case "darwin":
		return macApp("Chromium", "Chromium")
	case "windows":
		return []string{joinWin(winEnv("LOCALAPPDATA"), "Chromium", "Application", "chrome.exe")}
	default:
		return []string{"/usr/bin/chromium", "/usr/bin/chromium-browser", "/snap/bin/chromium"}
	}
}

// bravePaths lists the usual install places of Brave.
func bravePaths(goos string) []string {
	switch goos {
	case "darwin":
		return macApp("Brave Browser", "Brave Browser")
	case "windows":
		return []string{joinWin(winEnv("ProgramFiles"), "BraveSoftware", "Brave-Browser", "Application", "brave.exe")}
	default:
		return []string{"/usr/bin/brave-browser", "/usr/bin/brave", "/opt/brave.com/brave/brave"}
	}
}

// vivaldiPaths lists the usual install places of Vivaldi.
func vivaldiPaths(goos string) []string {
	switch goos {
	case "darwin":
		return macApp("Vivaldi", "Vivaldi")
	case "windows":
		return []string{joinWin(winEnv("ProgramFiles"), "Vivaldi", "Application", "vivaldi.exe")}
	default:
		return []string{"/usr/bin/vivaldi", "/opt/vivaldi/vivaldi"}
	}
}

// yandexPaths lists the usual install places of Yandex Browser: on Windows it
// usually lives in the per-user LOCALAPPDATA, on macOS in either Applications
// folder.
func yandexPaths(goos string) []string {
	switch goos {
	case "darwin":
		return macApp("Yandex", "Yandex")
	case "windows":
		return []string{
			joinWin(winEnv("LOCALAPPDATA"), "Yandex", "YandexBrowser", "Application", "browser.exe"),
			joinWin(winEnv("ProgramFiles(x86)"), "Yandex", "YandexBrowser", "Application", "browser.exe"),
		}
	default:
		return []string{"/usr/bin/yandex-browser"}
	}
}

// macApp builds the executable paths inside an .app bundle: the system
// Applications folder first, then the user one, where apps installed without
// administrator rights land. An unreadable home leaves the second path out,
// and Find skips empty paths anyway.
func macApp(bundle, exe string) []string {
	paths := []string{filepath.Join("/Applications", bundle+".app", "Contents", "MacOS", exe)}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		paths = append(paths, filepath.Join(home, "Applications", bundle+".app", "Contents", "MacOS", exe))
	}
	return paths
}

// winEnv reads one environment variable, trimmed and empty when it is not set.
func winEnv(name string) string { return strings.TrimSpace(os.Getenv(name)) }

// joinWin joins the base with the parts and returns nothing when the base is
// not set: an empty base would otherwise become a path relative to the working
// directory, which is never where a browser is installed.
func joinWin(base string, parts ...string) string {
	if base == "" {
		return ""
	}
	return filepath.Join(append([]string{base}, parts...)...)
}
