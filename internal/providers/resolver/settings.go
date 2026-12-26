// Package resolver parses the Agentum settings and maps model references like
// "lan/qwen3" or "openrouter/anthropic/claude" to the provider that serves
// them. The legacy {"endpoint","model"} settings keep working as a single
// provider named "lan".
package resolver

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agentum/internal/policy"
)

// DefaultProviderName is the name of the provider the legacy settings format
// describes, and the preferred default when a providers list has it.
const DefaultProviderName = "lan"

// ReadSettingsFile bootstraps a checkout or portable install from its public
// template. Never fall back to defaults for a broken or unreadable profile.
func ReadSettingsFile(path string) ([]byte, error) {
	const example = "settings.example.json"
	if strings.EqualFold(filepath.Base(path), example) {
		return nil, fmt.Errorf("%s — шаблон, укажите settings.json для локальных настроек", example)
	}
	data, err := os.ReadFile(path)
	if !errors.Is(err, os.ErrNotExist) || filepath.Base(path) != "settings.json" {
		return data, err
	}
	template := filepath.Join(filepath.Dir(path), example)
	data, readErr := os.ReadFile(template)
	if errors.Is(readErr, os.ErrNotExist) {
		return nil, err
	}
	if readErr != nil {
		return nil, readErr
	}
	if _, err := ParseSettings(data); err != nil {
		return nil, fmt.Errorf("%s: %w", template, err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return os.ReadFile(path)
	}
	if err != nil {
		return nil, err
	}
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		os.Remove(path)
		return nil, err
	}
	return data, nil
}

// The authorization modes of a provider: the empty string is the Bearer key
// of the keystore or the environment, ChatGPTAuth is the subscription
// sign-in of internal/chatgptauth, and AnthropicAuth is the Anthropic
// Messages API with the Bearer-style key of the keystore.
const (
	ChatGPTAuth       = "chatgpt"
	ChatGPTBackendURL = "https://chatgpt.com/backend-api/codex"
	AnthropicAuth     = "anthropic"
	AnthropicAPIURL   = "https://api.anthropic.com"
	QwenAuth          = "qwen"
	// QwenAPIURL is the OpenAI-compatible API root the Qwen sign-in serves
	// (the CLI calls it the subscription endpoint); the DashScope root stays
	// the one for pay-as-you-go API keys.
	QwenAPIURL = "https://api.qwen.ai/compatible-mode/v1"
)

// Pricing holds prices per one million tokens. Zero means unknown.
type Pricing struct {
	InputPer1M  float64 `json:"inputPer1M"`
	OutputPer1M float64 `json:"outputPer1M"`
}

// ProviderConfig is one entry of the "providers" list in settings.json. The
// Bearer token is never part of the file: APIKeyEnv names the environment
// variable that holds it.
type ProviderConfig struct {
	Name      string   `json:"name"`
	Endpoint  string   `json:"endpoint"`
	APIKeyEnv string   `json:"apiKeyEnv"`
	Models    []string `json:"models"`
	Fallback  string   `json:"fallback"`
	Pricing   Pricing  `json:"pricing"`
	// Local marks the provider as staying on the local network. When nil, the
	// endpoint address decides: loopback and private ranges are local. The
	// mark is what the project data policy trusts for providers whose address
	// does not tell where they live.
	Local *bool `json:"local,omitempty"`
	// Auth selects how the provider connects: empty means the OpenAI-compatible
	// protocol with the Bearer key of the keystore or the environment;
	// "chatgpt" means the ChatGPT subscription sign-in, whose tokens
	// internal/chatgptauth keeps; "anthropic" means the Anthropic Messages
	// API, keyed by the keystore. The first two carry their own default
	// endpoint, so the form does not have to.
	Auth string `json:"auth,omitempty"`
}

// IsLocal reports whether the provider stays on the local network: the
// explicit "local" mark wins, otherwise the endpoint address decides.
func (c ProviderConfig) IsLocal() bool {
	if c.Local != nil {
		return *c.Local
	}
	return policy.IsLocalEndpoint(c.Endpoint)
}

// Info describes the provider for the project data policy.
func (c ProviderConfig) Info() policy.ProviderInfo {
	return policy.ProviderInfo{Name: c.Name, Endpoint: c.Endpoint, Local: c.IsLocal()}
}

// Binding is one resolved model reference.
type Binding struct {
	Provider ProviderConfig
	// Model is the concrete model ID sent to the provider, without the prefix.
	Model string
}

// Settings is the parsed settings.json.
type Settings struct {
	providers   map[string]ProviderConfig
	order       []string
	defaultName string
	model       string
}

// ParseSettings decodes settings bytes. The legacy {"endpoint","model"} form
// becomes a single provider named "lan"; a "providers" list wins when present,
// and its default provider is "lan" when listed, otherwise the first entry.
func ParseSettings(data []byte) (*Settings, error) {
	var raw struct {
		Endpoint  string           `json:"endpoint"`
		Model     string           `json:"model"`
		Providers []ProviderConfig `json:"providers"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("resolver: decode settings: %w", err)
	}
	s := &Settings{model: raw.Model, providers: make(map[string]ProviderConfig)}
	configs := raw.Providers
	if len(configs) == 0 {
		if strings.TrimSpace(raw.Endpoint) == "" {
			return nil, errors.New("resolver: settings need an endpoint or a providers list")
		}
		configs = []ProviderConfig{{Name: DefaultProviderName, Endpoint: raw.Endpoint}}
	}
	seen := make(map[string]bool, len(configs))
	for _, cfg := range configs {
		switch {
		case cfg.Name == "":
			return nil, errors.New("resolver: every provider needs a name")
		case seen[cfg.Name]:
			return nil, fmt.Errorf("resolver: duplicate provider %q", cfg.Name)
		case cfg.Auth != "" && cfg.Auth != ChatGPTAuth && cfg.Auth != AnthropicAuth && cfg.Auth != QwenAuth:
			return nil, fmt.Errorf("resolver: provider %q: неизвестный способ авторизации %q", cfg.Name, cfg.Auth)
		case strings.TrimSpace(cfg.Endpoint) == "":
			switch cfg.Auth {
			case ChatGPTAuth:
				// The subscription provider knows its backend: an absent endpoint
				// defaults to it, so the form does not have to carry the address.
				cfg.Endpoint = ChatGPTBackendURL
			case AnthropicAuth:
				cfg.Endpoint = AnthropicAPIURL
			case QwenAuth:
				cfg.Endpoint = QwenAPIURL
			default:
				return nil, fmt.Errorf("resolver: provider %q needs an endpoint", cfg.Name)
			}
		}
		seen[cfg.Name] = true
		s.providers[cfg.Name] = cfg
		s.order = append(s.order, cfg.Name)
	}
	s.defaultName = DefaultProviderName
	if !seen[s.defaultName] {
		s.defaultName = s.order[0]
	}
	for _, cfg := range configs {
		if strings.TrimSpace(cfg.Fallback) == "" {
			continue
		}
		if _, err := s.Resolve(cfg.Fallback); err != nil {
			return nil, fmt.Errorf("resolver: provider %q fallback: %w", cfg.Name, err)
		}
	}
	return s, nil
}

// Providers returns the provider configurations in the order they appear.
func (s *Settings) Providers() []ProviderConfig {
	out := make([]ProviderConfig, 0, len(s.order))
	for _, name := range s.order {
		out = append(out, s.providers[name])
	}
	return out
}

// Default returns the name of the default provider.
func (s *Settings) Default() string { return s.defaultName }

// DefaultProvider returns the configuration of the default provider.
func (s *Settings) DefaultProvider() ProviderConfig { return s.providers[s.defaultName] }

// Model returns the model reference configured for startup; it may be empty.
func (s *Settings) Model() string { return s.model }

// Resolve maps a model reference to a provider. "prefix/model" selects the
// provider named prefix and sends the rest as the model ID, so
// "openrouter/anthropic/claude" keeps its second slash. A reference without a
// known prefix goes to the default provider with the whole reference as the
// model ID.
func (s *Settings) Resolve(ref string) (Binding, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return Binding{}, errors.New("resolver: empty model reference")
	}
	if prefix, rest, ok := strings.Cut(ref, "/"); ok && rest != "" {
		if cfg, found := s.providers[prefix]; found {
			return Binding{Provider: cfg, Model: rest}, nil
		}
	}
	cfg := s.providers[s.defaultName]
	return Binding{Provider: cfg, Model: ref}, nil
}
