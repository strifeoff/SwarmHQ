package resolver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const twoProviders = `{
  "model": "lan/qwen3",
  "providers": [
    {"name": "cloud", "endpoint": "https://cloud.example.com/v1", "apiKeyEnv": "CLOUD_KEY", "models": ["gpt-5"], "fallback": "lan/qwen3", "pricing": {"inputPer1M": 1.5, "outputPer1M": 6}},
    {"name": "lan", "endpoint": "http://127.0.0.1:11434/v1", "models": ["qwen3"]}
  ]
}`

func TestReadSettingsFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	template := filepath.Join(dir, "settings.example.json")
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ReadSettingsFile(path); !os.IsNotExist(err) {
		t.Fatalf("missing profile without a template: %v", err)
	}
	write(template, "{")
	if _, err := ReadSettingsFile(path); err == nil {
		t.Fatal("invalid template accepted")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("invalid template created a profile")
	}
	write(template, twoProviders)
	for _, name := range []string{template, filepath.Join(dir, "other.json")} {
		if _, err := ReadSettingsFile(name); err == nil {
			t.Fatalf("unexpected profile: %s", name)
		}
	}
	check := func(want string) {
		t.Helper()
		data, err := ReadSettingsFile(path)
		if err != nil || string(data) != want {
			t.Fatalf("unexpected profile contents, err=%v", err)
		}
		onDisk, err := os.ReadFile(path)
		if err != nil || string(onDisk) != want {
			t.Fatalf("unexpected file contents, err=%v", err)
		}
	}
	check(twoProviders)
	for _, local := range []string{`{"endpoint":"http://localhost:9000/v1"}`, "{", ""} {
		write(path, local)
		check(local)
	}
}

func TestParseSettingsLegacy(t *testing.T) {
	s, err := ParseSettings([]byte(`{"endpoint":"http://127.0.0.1:11434/v1","model":"qwen3"}`))
	if err != nil {
		t.Fatal(err)
	}
	if s.Default() != DefaultProviderName || len(s.Providers()) != 1 {
		t.Fatalf("default = %q, providers = %+v", s.Default(), s.Providers())
	}
	if got := s.Providers()[0]; got.Name != "lan" || got.Endpoint != "http://127.0.0.1:11434/v1" {
		t.Errorf("legacy provider = %+v", got)
	}
	if s.Model() != "qwen3" {
		t.Errorf("Model() = %q", s.Model())
	}
	binding, err := s.Resolve("qwen3")
	if err != nil || binding.Provider.Name != "lan" || binding.Model != "qwen3" {
		t.Errorf("Resolve: %+v, %v", binding, err)
	}
}

func TestParseSettings(t *testing.T) {
	s, err := ParseSettings([]byte(twoProviders))
	if err != nil {
		t.Fatal(err)
	}
	if s.Default() != "lan" {
		t.Errorf("default = %q, want the listed lan", s.Default())
	}
	if len(s.Providers()) != 2 || s.Providers()[0].Name != "cloud" {
		t.Fatalf("providers = %+v", s.Providers())
	}
	cloud := s.Providers()[0]
	if cloud.APIKeyEnv != "CLOUD_KEY" || cloud.Fallback != "lan/qwen3" || cloud.Pricing.InputPer1M != 1.5 {
		t.Errorf("cloud = %+v", cloud)
	}
}

func TestParseSettingsDefaultWithoutLan(t *testing.T) {
	s, err := ParseSettings([]byte(`{"providers":[{"name":"openai","endpoint":"https://api.openai.com/v1"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if s.Default() != "openai" {
		t.Errorf("default = %q, want the first provider", s.Default())
	}
}

// TestParseSettingsAuthDefaults pins the providers that carry their own
// address: the ChatGPT subscription backend and the Anthropic API root.
func TestParseSettingsAuthDefaults(t *testing.T) {
	s, err := ParseSettings([]byte(`{"providers":[
		{"name":"chatgpt","auth":"chatgpt"},
		{"name":"anthropic","auth":"anthropic"}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]string{}
	for _, p := range s.Providers() {
		byName[p.Name] = p.Endpoint
	}
	if got := byName["chatgpt"]; got != ChatGPTBackendURL {
		t.Errorf("chatgpt endpoint = %q", got)
	}
	if got := byName["anthropic"]; got != AnthropicAPIURL {
		t.Errorf("anthropic endpoint = %q", got)
	}
	if _, err := ParseSettings([]byte(`{"providers":[{"name":"a","auth":"weird"}]}`)); err == nil {
		t.Error("accepted an unknown auth mode")
	}
}

func TestParseSettingsErrors(t *testing.T) {
	for _, body := range []string{
		`{}`,                // neither endpoint nor providers
		`{"endpoint":"  "}`, // blank legacy endpoint
		`not json`,          // garbage
		`{"providers":[{"endpoint":"http://x"}]}`,                         // missing name
		`{"providers":[{"name":"a"},{"name":"a","endpoint":"http://x"}]}`, // missing endpoint, then duplicate
		`{"providers":[{"name":"a","endpoint":"http://x"},{"name":"a","endpoint":"http://y"}]}`,
		`{"providers":[{"name":"a","endpoint":"http://x","fallback":" "}], "endpoint":""}`, // blank fallback with no endpoint? no: providers wins; blank fallback is skipped, so this must parse
	} {
		_, err := ParseSettings([]byte(body))
		if strings.Contains(body, `"fallback":" "`) {
			if err != nil {
				t.Errorf("ParseSettings(%s): %v, want the blank fallback skipped", body, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}

func TestResolve(t *testing.T) {
	s, err := ParseSettings([]byte(twoProviders))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		ref       string
		wantName  string
		wantModel string
	}{
		{"lan/qwen3", "lan", "qwen3"},
		{"cloud/gpt-5", "cloud", "gpt-5"},
		// Only the first slash separates the prefix; the rest is the model.
		{"cloud/anthropic/claude", "cloud", "anthropic/claude"},
		// An unknown prefix stays part of the model of the default provider.
		{"xyz/gpt-5", "lan", "xyz/gpt-5"},
		{"qwen3", "lan", "qwen3"},
		{" cloud/qwen3 ", "cloud", "qwen3"},
		{"lan/", "lan", "lan/"},
	} {
		binding, err := s.Resolve(test.ref)
		if err != nil {
			t.Errorf("Resolve(%q): %v", test.ref, err)
			continue
		}
		if binding.Provider.Name != test.wantName || binding.Model != test.wantModel {
			t.Errorf("Resolve(%q) = %q/%q, want %q/%q", test.ref, binding.Provider.Name, binding.Model, test.wantName, test.wantModel)
		}
	}
	if _, err := s.Resolve("   "); err == nil {
		t.Error("accepted an empty reference")
	}
	if _, err := s.Resolve(""); err == nil {
		t.Error("accepted an empty reference")
	}
}

// TestProviderLocalMark checks the "local" mark of a provider: the mark wins
// over the address, and without a mark the endpoint address decides whether
// the provider stays local.
func TestProviderLocalMark(t *testing.T) {
	s, err := ParseSettings([]byte(`{"providers":[
		{"name":"lan","endpoint":"http://127.0.0.1:11434/v1"},
		{"name":"home","endpoint":"http://192.168.1.10:8080/v1"},
		{"name":"marked-local","endpoint":"https://example.com/v1","local":true},
		{"name":"marked-cloud","endpoint":"http://127.0.0.1:2/v1","local":false}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"lan": true, "home": true, "marked-local": true, "marked-cloud": false}
	for _, cfg := range s.Providers() {
		if got := cfg.IsLocal(); got != want[cfg.Name] {
			t.Errorf("IsLocal(%q) = %v, want %v", cfg.Name, got, want[cfg.Name])
		}
		info := cfg.Info()
		if info.Name != cfg.Name || info.Endpoint != cfg.Endpoint || info.Local != cfg.IsLocal() {
			t.Errorf("Info(%q) = %+v", cfg.Name, info)
		}
	}
}

func TestQwenAuthProviderNeedsNoEndpoint(t *testing.T) {
	settings, err := ParseSettings([]byte(`{"providers": [
		{"name": "qwen", "auth": "qwen", "local": false, "models": ["coder-model"]}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	var cfg ProviderConfig
	for _, p := range settings.Providers() {
		if p.Name == "qwen" {
			cfg = p
		}
	}
	if cfg.Endpoint != QwenAPIURL {
		t.Errorf("endpoint = %q, want the DashScope default", cfg.Endpoint)
	}
	if cfg.Auth != QwenAuth {
		t.Errorf("auth = %q", cfg.Auth)
	}
	if settings.Default() != "qwen" || cfg.IsLocal() {
		t.Error("the subscription provider must serve the default and stay cloud")
	}
}
