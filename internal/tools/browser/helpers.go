package browser

// This file holds the shared helpers of the tools: the confirmation, the
// journal events, the timeout bounds, and the search for a browser binary.

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"agentum/internal/agentlog"
)

// errBrowserNotFound is the clear message the model and the user get when no
// Chrome or Chromium is installed.
type errBrowserNotFound struct{ path string }

func (e errBrowserNotFound) Error() string {
	if e.path != "" {
		return "браузер не найден по пути " + e.path + ": установите Google Chrome или Chromium, либо укажите путь в конфиге пака"
	}
	return "браузер не найден: установите Google Chrome или Chromium, либо укажите путь в конфиге пака (-browser-path)"
}

// errNoConfirmer reports that the confirmation is unavailable, so the
// operation is refused instead of running.
type errNoConfirmer struct{}

func (errNoConfirmer) Error() string {
	return "подтверждение пользователя недоступно: операция отклонена"
}

// confirm asks the user whether the operation may run.
func (b *Browser) confirm(description string) (bool, error) {
	if b.opts.Approve == nil {
		return false, errNoConfirmer{}
	}
	return b.opts.Approve(description)
}

// op records one operation on the event journal.
func (b *Browser) op(tool, detail, state string) {
	if b.opts.Journal == nil {
		return
	}
	b.opts.Journal.Record(b.opts.Slot, agentlog.KindCapabilityOp, map[string]string{
		"pack": "browser", "tool": tool, "detail": clip(detail, 300), "state": state,
	})
}

// missing records an operation that could not run because a dependency is
// absent.
func (b *Browser) missing(tool, what string) {
	if b.opts.Journal == nil {
		return
	}
	b.opts.Journal.Record(b.opts.Slot, agentlog.KindCapabilityMissing, map[string]string{
		"pack": "browser", "tool": tool, "missing": clip(what, 300),
	})
}

// timeoutFor bounds one operation: the argument wins when positive, the config
// default otherwise, and MaxTimeout is the ceiling.
func (b *Browser) timeoutFor(seconds int) time.Duration {
	if seconds > 0 {
		t := time.Duration(seconds) * time.Second
		if t > MaxTimeout {
			return MaxTimeout
		}
		return t
	}
	return b.cfg.Timeout
}

// clip trims text to n runes for the journal and the confirmations.
func clip(text string, n int) string {
	text = strings.TrimSpace(text)
	runes := []rune(text)
	if len(runes) <= n {
		return text
	}
	return string(runes[:n]) + "…"
}

// findChrome looks for a Chrome or Chromium binary on the system, the way the
// pack reports it before starting anything.
func findChrome() (string, error) {
	var names []string
	switch runtime.GOOS {
	case "darwin":
		names = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"google-chrome",
			"chromium",
		}
	case "windows":
		names = []string{"chrome", "msedge", "chromium"}
	default:
		names = []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"}
	}
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		} else if _, statErr := os.Stat(name); statErr == nil {
			return name, nil
		}
	}
	return "", errBrowserNotFound{}
}
