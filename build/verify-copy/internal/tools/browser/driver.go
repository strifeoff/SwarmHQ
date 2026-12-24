package browser

// This file drives a real browser through chromedp: one allocator per Browser,
// a dedicated profile directory, and the five operations the tools expose. The
// browser process starts on the first operation and dies with Close.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync"

	"github.com/chromedp/chromedp"
)

// chromedpDriver is the real Driver: it keeps one browser session alive for
// the whole run of the tools.
type chromedpDriver struct {
	cfg Config

	mu          sync.Mutex
	allocCtx    context.Context
	cancelAlloc context.CancelFunc
	sessCtx     context.Context
	cancelSess  context.CancelFunc
	profile     string
}

// newChromedpDriver prepares the profile directory; the browser itself starts
// on the first action.
func newChromedpDriver(cfg Config) (*chromedpDriver, error) {
	profile := cfg.ProfileDir
	if profile == "" {
		dir, err := os.MkdirTemp("", "agentum-browser-")
		if err != nil {
			return nil, fmt.Errorf("профиль браузера: %w", err)
		}
		profile = dir
	} else if err := os.MkdirAll(profile, 0o700); err != nil {
		return nil, fmt.Errorf("профиль браузера %s: %w", profile, err)
	}
	return &chromedpDriver{cfg: cfg, profile: profile}, nil
}

// ProfileDir returns the directory the browser keeps its profile in.
func (d *chromedpDriver) ProfileDir() string { return d.profile }

// ensure starts the browser session once.
func (d *chromedpDriver) ensure() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.sessCtx != nil {
		return nil
	}
	opts := []chromedp.ExecAllocatorOption{
		chromedp.NoFirstRun,
		chromedp.NoDefaultBrowserCheck,
		chromedp.UserDataDir(d.profile),
	}
	if !d.cfg.Headed {
		opts = append(opts, chromedp.Headless)
	}
	if d.cfg.ChromePath != "" {
		opts = append(opts, chromedp.ExecPath(d.cfg.ChromePath))
	}
	alloc, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	sessCtx, cancelSess := chromedp.NewContext(alloc)
	d.allocCtx, d.cancelAlloc, d.sessCtx, d.cancelSess = alloc, cancelAlloc, sessCtx, cancelSess
	return nil
}

// bridge ties the caller's context — its cancellation and its timeout — into
// the chromedp session, so a stopped or a timed-out call stops the browser
// action instead of leaking it.
func (d *chromedpDriver) bridge(ctx context.Context) (context.Context, context.CancelFunc) {
	runCtx, cancel := context.WithCancel(d.sessCtx)
	go func() {
		select {
		case <-ctx.Done():
			cancel()
		case <-runCtx.Done():
		}
	}()
	return runCtx, cancel
}

func (d *chromedpDriver) Navigate(ctx context.Context, raw string) error {
	if err := d.ensure(); err != nil {
		return err
	}
	runCtx, cancel := d.bridge(ctx)
	defer cancel()
	return chromedp.Do(runCtx, chromedp.Navigate(raw))
}

func (d *chromedpDriver) Screenshot(ctx context.Context) ([]byte, error) {
	if err := d.ensure(); err != nil {
		return nil, err
	}
	runCtx, cancel := d.bridge(ctx)
	defer cancel()
	return chromedp.Run(runCtx, chromedp.FullScreenshot(90))
}

func (d *chromedpDriver) Text(ctx context.Context) (string, error) {
	if err := d.ensure(); err != nil {
		return "", err
	}
	runCtx, cancel := d.bridge(ctx)
	defer cancel()
	return chromedp.Run(runCtx, chromedp.Evaluate[string]("document.body ? document.body.innerText : ''"))
}

func (d *chromedpDriver) Click(ctx context.Context, selector string) error {
	if err := d.ensure(); err != nil {
		return err
	}
	runCtx, cancel := d.bridge(ctx)
	defer cancel()
	return chromedp.Do(runCtx, chromedp.Click(chromedp.CSS(selector)))
}

func (d *chromedpDriver) Evaluate(ctx context.Context, script string) (string, error) {
	if err := d.ensure(); err != nil {
		return "", err
	}
	runCtx, cancel := d.bridge(ctx)
	defer cancel()
	value, err := chromedp.Run(runCtx, chromedp.Evaluate[any](script))
	if err != nil {
		return "", err
	}
	if value == nil {
		return "(без результата)", nil
	}
	if text, ok := value.(string); ok {
		return text, nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprint(value), nil
	}
	return string(encoded), nil
}

// Close stops the browser and waits for the process to exit.
func (d *chromedpDriver) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cancelSess != nil {
		d.cancelSess()
		d.cancelSess = nil
		d.sessCtx = nil
	}
	if d.cancelAlloc != nil {
		d.cancelAlloc()
		d.cancelAlloc = nil
		d.allocCtx = nil
	}
	return nil
}
