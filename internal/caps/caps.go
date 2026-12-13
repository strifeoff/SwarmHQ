// Package caps wires the capability packs of Agentum — OS automation, the
// browser, REAPER, and the screen — into the tool registry of a run and the
// slot specifications. It reads the "caps" section of settings.json, builds
// the packs behind the confirmation callback of the run, and registers their
// tools next to the workspace tools. The screen pack asks a vision model
// about a capture through the provider registry, so the request goes through
// the same routing, fallback, and accounting as every other model call.
package caps

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"agentum/internal/agentlog"
	"agentum/internal/core"
	"agentum/internal/tools/browser"
	"agentum/internal/tools/ospack"
	"agentum/internal/tools/reaper"
	"agentum/internal/tools/screen"
)

// Config is the "caps" section of settings.json. Every section is optional:
// a run that names none of them gets no capability tools.
type Config struct {
	// OS enables the OS automation tools: open_url, the platform script
	// runners, and notify.
	OS bool `json:"os"`
	// Browser enables the browser tools driven by chromedp.
	Browser *browser.Config `json:"browser"`
	// REAPER enables the REAPER tools.
	REAPER *reaper.Config `json:"reaper"`
	// Screen enables the screen capture tool.
	Screen *screen.Config `json:"screen"`
}

// Vision asks a vision model about one image data URL. The real implementation
// is the provider registry of the run; tests inject a fake.
type Vision func(ctx context.Context, prompt, imageDataURL string) (string, error)

// Setup builds the capability tools and registers them. A nil or empty Config
// registers nothing. The confirmation callback is the same one the run uses
// for run_command, so every dangerous operation of every pack waits for the
// user.
//
// The returned function closes the packs that own a process or a connection —
// the browser (its Chrome) and REAPER — and is always safe to call, also when
// Setup failed: it closes whatever was opened, in the reverse order. The run
// defers it so a browser started by a tool does not outlive the program.
func Setup(registry *core.ToolRegistry, cfg *Config, journal *agentlog.Journal, approve ospack.Approve, vision Vision) (func(), error) {
	closers := []func(){}
	closeAll := func() {
		for i := len(closers) - 1; i >= 0; i-- {
			closers[i]()
		}
		closers = nil
	}
	if registry == nil || cfg == nil {
		return closeAll, nil
	}
	if cfg.OS {
		for _, tool := range ospack.NewTools(ospack.Options{Journal: journal}, approve) {
			if err := registry.Register(tool); err != nil {
				return closeAll, fmt.Errorf("пак OS: %w", err)
			}
		}
	}
	if cfg.Browser != nil {
		b := browser.New(*cfg.Browser, browser.Options{Journal: journal, Approve: browser.Approve(approve)})
		closers = append(closers, func() { _ = b.Close() })
		for _, tool := range b.Tools() {
			if err := registry.Register(tool); err != nil {
				return closeAll, fmt.Errorf("пак браузера: %w", err)
			}
		}
	}
	if cfg.REAPER != nil {
		p := reaper.New(*cfg.REAPER, reaper.Options{Journal: journal, Approve: reaper.Approve(approve)})
		closers = append(closers, func() { _ = p.Close() })
		for _, tool := range p.Tools() {
			if err := registry.Register(tool); err != nil {
				return closeAll, fmt.Errorf("пак REAPER: %w", err)
			}
		}
	}
	if cfg.Screen != nil {
		s := screen.New(*cfg.Screen, screen.Options{Journal: journal, Approve: screen.Approve(approve), Ask: visionAsk(vision)})
		for _, tool := range s.Tools() {
			if err := registry.Register(tool); err != nil {
				return closeAll, fmt.Errorf("пак экрана: %w", err)
			}
		}
	}
	return closeAll, nil
}

// visionAsk builds the screen pack's model request. Without a vision request
// the pack refuses a prompt with a clear message; with one, the image travels
// to the provider of the run as a multimodal message.
func visionAsk(vision Vision) func(prompt, imageDataURL string) (string, error) {
	if vision == nil {
		return nil
	}
	return func(prompt, imageDataURL string) (string, error) {
		return vision(context.Background(), prompt, imageDataURL)
	}
}

// DecodeSettings reads the "caps" section out of settings bytes. A settings
// file without the section yields a nil Config, which registers nothing.
func DecodeSettings(data []byte) (*Config, error) {
	var raw struct {
		Caps *Config `json:"caps"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("настройки: %w", err)
	}
	return raw.Caps, nil
}

// Full returns a config with every pack enabled, so a run offers the whole
// capability pool to the role editor and lets any role be granted any
// capability. The user's own section is honoured where the settings name one
// (a configured browser, REAPER, or screen keeps its settings); a pack the
// settings leave out falls back to a zero default, which the pack resolves at
// call time (a temporary profile, the system Chrome search, artifact-only
// screen capture). OS automation is always on. The heavy work of every pack is
// lazy — registering the tools never starts a browser or a DAW — so a run that
// is granted none of them pays nothing at the start.
func Full(cfg *Config) *Config {
	out := &Config{OS: true}
	if cfg != nil {
		out.Browser = cfg.Browser
		out.REAPER = cfg.REAPER
		out.Screen = cfg.Screen
	}
	if out.Browser == nil {
		out.Browser = &browser.Config{}
	}
	if out.REAPER == nil {
		out.REAPER = &reaper.Config{}
	}
	if out.Screen == nil {
		out.Screen = &screen.Config{}
	}
	return out
}

// Names lists the tool names the configuration enables, for the startup
// report of the command line.
func (c *Config) Names() []string {
	if c == nil {
		return nil
	}
	var names []string
	if c.OS {
		names = append(names, "open_url", "run_applescript", "run_powershell", "run_shell_script", "notify")
	}
	if c.Browser != nil {
		names = append(names, "browser_navigate", "browser_screenshot", "browser_extract_text", "browser_click", "browser_evaluate")
	}
	if c.REAPER != nil {
		names = append(names, "reaper_write_midi_track", "reaper_add_groove", "reaper_render", "reaper_osc_play", "reaper_osc_raw")
	}
	if c.Screen != nil {
		names = append(names, "screen_capture")
	}
	return names
}

// ProviderVision returns a Vision that asks the model reference through the
// provider of the run. The reference is resolved on every call, so the /use
// command and the fallback keep working.
func ProviderVision(resolve func(ref string) (core.Provider, string, error), defaultRef string) Vision {
	return func(ctx context.Context, prompt, imageDataURL string) (string, error) {
		ref := strings.TrimSpace(defaultRef)
		provider, model, err := resolve(ref)
		if err != nil {
			return "", fmt.Errorf("vision-модель %q: %w", ref, err)
		}
		messages := []core.Message{{
			Role:    "user",
			Content: prompt,
			Images:  []string{imageDataURL},
		}}
		return provider.Chat(ctx, model, messages)
	}
}
