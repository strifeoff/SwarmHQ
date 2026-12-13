package caps

// Tests for the capability wiring: the settings decoding, the registration
// of the packs, and the vision request. Every pack runs against its fake
// internals, so no real browser, REAPER, or screen is needed.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"agentum/internal/core"
	"agentum/internal/tools/browser"
	"agentum/internal/tools/reaper"
	"agentum/internal/tools/screen"
)

func TestDecodeSettings(t *testing.T) {
	cfg, err := DecodeSettings([]byte(`{"endpoint":"http://127.0.0.1:1/v1","model":"m"}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg != nil {
		t.Errorf("no caps section, got %+v", cfg)
	}
	cfg, err = DecodeSettings([]byte(`{"caps":{"os":true,"browser":{"headless":true}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg == nil || !cfg.OS || cfg.Browser == nil || cfg.Browser.Headed {
		t.Errorf("caps = %+v", cfg)
	}
	if _, err := DecodeSettings([]byte(`{`)); err == nil {
		t.Error("broken settings accepted")
	}
}

func TestSetupRegistersPacks(t *testing.T) {
	registry := core.NewToolRegistry()
	cfg := &Config{
		OS:      true,
		Browser: &browser.Config{},
		REAPER:  &reaper.Config{},
		Screen:  &screen.Config{},
	}
	vision := func(ctx context.Context, prompt, image string) (string, error) { return "ответ", nil }
	capsClose, err := Setup(registry, cfg, nil, yes, vision)
	defer capsClose()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"open_url", "run_applescript", "run_powershell", "run_shell_script", "notify",
		"browser_navigate", "browser_screenshot", "browser_extract_text", "browser_click", "browser_evaluate",
		"reaper_write_midi_track", "reaper_add_groove", "reaper_render", "reaper_osc_play", "reaper_osc_raw",
		"screen_capture",
	} {
		if _, ok := registry.Get(name); !ok {
			t.Errorf("tool %q is not registered", name)
		}
	}
}

func TestSetupEmpty(t *testing.T) {
	registry := core.NewToolRegistry()
	capsClose, err := Setup(registry, nil, nil, yes, nil)
	defer capsClose()
	if err != nil {
		t.Fatal(err)
	}
	if registry.Len() != 0 {
		t.Errorf("empty config registered %d tools", registry.Len())
	}
	nilClose, err := Setup(nil, &Config{OS: true}, nil, yes, nil)
	nilClose()
	if err != nil {
		t.Errorf("nil registry = %v", err)
	}
}

func TestFull(t *testing.T) {
	// A settings file without caps still yields the whole pool: every pack is
	// enabled with a zero default, and Setup registers all of their tools.
	registry := core.NewToolRegistry()
	capsClose, err := Setup(registry, Full(nil), nil, yes, nil)
	defer capsClose()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"open_url", "notify",
		"browser_navigate", "browser_click",
		"reaper_render", "reaper_osc_raw",
		"screen_capture",
	} {
		if _, ok := registry.Get(name); !ok {
			t.Errorf("Full(nil): tool %q is not registered", name)
		}
	}
	// The user's own pack settings are honoured, not overwritten by defaults.
	user := &Config{Browser: &browser.Config{Headed: true}}
	full := Full(user)
	if !full.OS || full.Browser == nil || !full.Browser.Headed {
		t.Errorf("Full kept neither the user browser nor OS: %+v", full)
	}
	if full.REAPER == nil || full.Screen == nil {
		t.Errorf("Full left a pack unset: %+v", full)
	}
}

func TestSetupScreenWithoutVision(t *testing.T) {
	registry := core.NewToolRegistry()
	cfg := &Config{Screen: &screen.Config{}}
	capsClose, err := Setup(registry, cfg, nil, yes, nil)
	defer capsClose()
	if err != nil {
		t.Fatal(err)
	}
	tool, _ := registry.Get("screen_capture")
	// A prompt without a vision model is a clear tool error, not a crash.
	_, err = tool.Run(context.Background(), json.RawMessage(`{"prompt":"что?"}`))
	if err == nil {
		t.Error("a vision request ran without a model")
	}
}

func TestNames(t *testing.T) {
	cfg := &Config{OS: true, Screen: &screen.Config{}}
	names := cfg.Names()
	if len(names) != 6 {
		t.Errorf("Names = %v", names)
	}
	var cfgNil *Config
	if cfgNil.Names() != nil {
		t.Error("nil config has names")
	}
}

func TestProviderVision(t *testing.T) {
	var gotRef string
	provider := &fakeProvider{}
	vision := ProviderVision(func(ref string) (core.Provider, string, error) {
		gotRef = ref
		return provider, "m", nil
	}, "lan/vision-model")
	out, err := vision(context.Background(), "что на экране?", "data:image/png;base64,AAAA")
	if err != nil {
		t.Fatal(err)
	}
	if out != "видео" {
		t.Errorf("output = %q", out)
	}
	if gotRef != "lan/vision-model" {
		t.Errorf("reference = %q", gotRef)
	}
	if len(provider.messages) != 1 || len(provider.messages[0].Images) != 1 {
		t.Errorf("messages = %+v", provider.messages)
	}
	// A broken reference is a clear error.
	broken := ProviderVision(func(string) (core.Provider, string, error) {
		return nil, "", errors.New("нет такой модели")
	}, "nope")
	if _, err := broken(context.Background(), "что?", "data:image/png;base64,AA"); err == nil || !strings.Contains(err.Error(), "нет такой модели") {
		t.Errorf("broken vision = %v", err)
	}
}

// fakeProvider answers every request with a fixed text and records the messages.
type fakeProvider struct {
	messages []core.Message
}

func (p *fakeProvider) Models(context.Context) ([]string, error) { return nil, nil }

func (p *fakeProvider) Chat(_ context.Context, _ string, messages []core.Message) (string, error) {
	p.messages = messages
	return "видео", nil
}

func (p *fakeProvider) ChatStream(context.Context, string, []core.Message, []core.ToolSpec, func(core.StreamEvent) error) error {
	return nil
}

func yes(string) (bool, error) { return true, nil }
