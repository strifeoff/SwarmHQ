// Package browser provides the browser tools of Agentum, driven by chromedp
// over the Chrome DevTools Protocol. The browser runs with its own throwaway
// profile directory: no cookies, no extensions, and no settings of the user's
// browser are ever read. Every tool is an internet tool, so the data policy of
// a project checks it before it runs, and the operations that act on the page
// (click, evaluate) wait for the user's confirmation. Screenshots are written
// as files and named as artifacts: the model gets a path, never base64.
package browser

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"agentum/internal/agentlog"
	"agentum/internal/core"
)

// DefaultTimeout bounds one browser operation; MaxTimeout is the largest the
// tool arguments may ask for.
const (
	DefaultTimeout = 30 * time.Second
	MaxTimeout     = 5 * time.Minute
	// maxTextRunes caps the page text the extract tool returns.
	maxTextRunes = 20000
)

// Approve confirms a dangerous action before it runs, with the shape of the
// run_command confirmation. A nil Approve disables click and evaluate.
type Approve func(description string) (bool, error)

// Config describes the browser the tools drive.
type Config struct {
	// ChromePath is an explicit browser binary; empty lets the pack search the
	// system for Chrome or Chromium.
	ChromePath string
	// Headed shows the browser window; the default is headless.
	Headed bool
	// ProfileDir is the browser profile directory; empty creates a temporary
	// one that Close removes. The profile is always separate from the user's.
	ProfileDir string
	// ArtifactDir is where screenshots are written; empty uses a temporary one.
	ArtifactDir string
	// Timeout bounds one operation when the tool arguments do not name one.
	Timeout time.Duration
	// Driver replaces the real browser session; tests inject a fake here. When
	// it is set, the pack never searches for or starts a browser.
	Driver Driver
}

// Options configures the journal and the confirmation.
type Options struct {
	// Journal records the events of every operation; nil records nothing.
	Journal *agentlog.Journal
	// Slot names the journal slot the events are recorded under; empty uses
	// "browser".
	Slot string
	// Approve confirms click and evaluate; nil disables both tools.
	Approve Approve
}

// Driver is the browser session the tools act on. The chromedp implementation
// starts a real browser on first use; tests inject a fake.
type Driver interface {
	Navigate(ctx context.Context, url string) error
	Screenshot(ctx context.Context) ([]byte, error)
	Text(ctx context.Context) (string, error)
	Click(ctx context.Context, selector string) error
	Evaluate(ctx context.Context, script string) (string, error)
	ProfileDir() string
	Close() error
}

// Browser owns one browser session and the tools that act on it. It is safe
// for concurrent use: the session starts on first use and Close ends it.
type Browser struct {
	cfg  Config
	opts Options

	mu      sync.Mutex
	driver  Driver
	profile string
}

// New returns the browser with its tools; no browser process starts until the
// first operation.
func New(cfg Config, opts Options) *Browser {
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	if opts.Slot == "" {
		opts.Slot = "browser"
	}
	return &Browser{cfg: cfg, opts: opts}
}

// Tools returns the browser tools in registration order.
func (b *Browser) Tools() []core.Tool {
	return []core.Tool{
		&navigateTool{toolBase{b}},
		&screenshotTool{toolBase{b}},
		&extractTextTool{toolBase{b}},
		&clickTool{toolBase{b}},
		&evaluateTool{toolBase{b}},
	}
}

// Close ends the browser session and removes the temporary profile the pack
// created, if any. An injected driver is left alone: the test owns it.
func (b *Browser) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.driver == nil {
		return nil
	}
	driver := b.driver
	b.driver = nil
	if b.cfg.Driver != nil {
		return nil
	}
	err := driver.Close()
	if b.profile != "" {
		_ = os.RemoveAll(b.profile)
		b.profile = ""
	}
	return err
}

// driverFor returns the browser session, starting it on first use.
func (b *Browser) driverFor() (Driver, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.driver != nil {
		return b.driver, nil
	}
	if b.cfg.Driver != nil {
		b.driver = b.cfg.Driver
		return b.driver, nil
	}
	if err := b.checkChrome(); err != nil {
		b.missing("browser", err.Error())
		return nil, err
	}
	driver, err := newChromedpDriver(b.cfg)
	if err != nil {
		b.missing("browser", err.Error())
		return nil, err
	}
	b.driver = driver
	if b.cfg.ProfileDir == "" {
		b.profile = driver.ProfileDir()
	}
	return driver, nil
}

// checkChrome reports a clear error when no browser can be started.
func (b *Browser) checkChrome() error {
	if b.cfg.ChromePath != "" {
		if _, err := os.Stat(b.cfg.ChromePath); err != nil {
			return errBrowserNotFound{b.cfg.ChromePath}
		}
		return nil
	}
	_, err := findChrome()
	return err
}

// writeArtifact saves one screenshot file and returns its path.
func (b *Browser) writeArtifact(name string, png []byte) (string, error) {
	dir := b.cfg.ArtifactDir
	if dir == "" {
		var err error
		dir, err = os.MkdirTemp("", "agentum-browser-shot-")
		if err != nil {
			return "", fmt.Errorf("каталог артефактов: %w", err)
		}
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("каталог артефактов %s: %w", dir, err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, png, 0o600); err != nil {
		return "", fmt.Errorf("не удалось сохранить скриншот: %w", err)
	}
	return path, nil
}
