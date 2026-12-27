// Package providers wires the configured providers into one routable backend:
// model references like "lan/qwen3" are routed to the right client, failed
// requests may fall back to another model, and every request is accounted in
// the shared usage tracker. The Registry itself implements core.Provider.
package providers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"agentum/internal/chatgptauth"
	"agentum/internal/core"
	"agentum/internal/policy"
	"agentum/internal/providers/anthropic"
	"agentum/internal/providers/chatgpt"
	"agentum/internal/providers/openai"
	"agentum/internal/providers/resolver"
	"agentum/internal/providers/usage"
	"agentum/internal/qwenauth"
)

// Registry routes model references to providers. It is safe for concurrent
// use; the token accounting is guarded by the tracker.
type Registry struct {
	settings    *resolver.Settings
	clients     map[string]*openai.Client
	providers   map[string]core.Provider
	tracker     *usage.Tracker
	fallback    func(from, to string)
	keySource   func(name string) string
	chatgptAuth *chatgptauth.Store
	qwenAuth    *qwenauth.Store
}

// RegistryOption customises a Registry at construction.
type RegistryOption func(*Registry)

// WithKeySource supplies the Bearer key of a provider from somewhere other
// than the environment — the keystore of the interface, for instance. The
// environment variable named in the provider config still wins, so exporting
// a key stays the way to rotate one without a restart.
func WithKeySource(fn func(name string) string) RegistryOption {
	return func(r *Registry) { r.keySource = fn }
}

// WithChatGPTAuth supplies the subscription tokens of the ChatGPT providers
// ("auth": "chatgpt"); without it such a provider fails to build, naming the
// missing sign-in.
func WithChatGPTAuth(store *chatgptauth.Store) RegistryOption {
	return func(r *Registry) { r.chatgptAuth = store }
}

func (r *Registry) ChatGPTBinding() string {
	if r == nil || r.chatgptAuth == nil {
		return ""
	}
	t, _ := r.chatgptAuth.Tokens()
	return t.Binding()
}

// PersonalChatGPT always uses the built-in endpoint and never falls back to
// another account or paid API. The client checks again after token refresh.
func (r *Registry) PersonalChatGPT(binding string, stream *http.Client) (*chatgpt.Client, error) {
	if binding == "" || r.ChatGPTBinding() != binding {
		return nil, errors.New("проверьте вход в ChatGPT на узле")
	}
	return chatgpt.New(chatgpt.Config{Auth: r.chatgptAuth, RequiredBinding: binding, Stream: stream})
}

// WithQwenAuth supplies the tokens of the Qwen sign-in ("auth": "qwen"); the
// OpenAI-compatible DashScope API serves them with the Bearer token, which
// the store refreshes on demand. Without it such a provider fails to build.
func WithQwenAuth(store *qwenauth.Store) RegistryOption {
	return func(r *Registry) { r.qwenAuth = store }
}

// NewRegistry builds one client per configured provider, wraps each in the
// usage accounting, and registers the provider prices.
func NewRegistry(s *resolver.Settings, opts ...RegistryOption) (*Registry, error) {
	r := &Registry{
		settings:  s,
		clients:   make(map[string]*openai.Client),
		providers: make(map[string]core.Provider),
		tracker:   usage.NewTracker(),
	}
	for _, opt := range opts {
		opt(r)
	}
	for _, cfg := range s.Providers() {
		if cfg.Auth == resolver.ChatGPTAuth {
			if r.chatgptAuth == nil {
				return nil, fmt.Errorf("provider %q: хранилище входа ChatGPT не настроено", cfg.Name)
			}
			client, err := chatgpt.New(chatgpt.Config{Auth: r.chatgptAuth, BaseURL: cfg.Endpoint})
			if err != nil {
				return nil, fmt.Errorf("provider %q: %w", cfg.Name, err)
			}
			r.tracker.SetPricing(cfg.Name, cfg.Pricing.InputPer1M, cfg.Pricing.OutputPer1M)
			r.providers[cfg.Name] = usage.New(client, r.tracker, cfg.Name)
			continue
		}
		if cfg.Auth == resolver.AnthropicAuth {
			client, err := anthropic.New(anthropic.Config{
				Endpoint:  cfg.Endpoint,
				APIKeyEnv: cfg.APIKeyEnv,
				APIKeyFunc: func() string {
					if r.keySource != nil {
						return r.keySource(cfg.Name)
					}
					return ""
				},
			})
			if err != nil {
				return nil, fmt.Errorf("provider %q: %w", cfg.Name, err)
			}
			r.tracker.SetPricing(cfg.Name, cfg.Pricing.InputPer1M, cfg.Pricing.OutputPer1M)
			r.providers[cfg.Name] = usage.New(client, r.tracker, cfg.Name)
			continue
		}
		if cfg.Auth == resolver.QwenAuth {
			if r.qwenAuth == nil {
				return nil, fmt.Errorf("provider %q: хранилище входа Qwen не настроено", cfg.Name)
			}
			// The Qwen sign-in speaks the OpenAI-compatible protocol: the
			// Bearer token comes from the store, refreshed on demand; the
			// configured endpoint stays the DashScope compatible mode.
			client, err := openai.New(openai.Config{
				Endpoint: cfg.Endpoint,
				APIKeyCtxFunc: func(ctx context.Context) (string, error) {
					tokens, err := r.qwenAuth.ValidToken(ctx)
					if err != nil {
						return "", err
					}
					return tokens.AccessToken, nil
				},
			})
			if err != nil {
				return nil, fmt.Errorf("provider %q: %w", cfg.Name, err)
			}
			r.tracker.SetPricing(cfg.Name, cfg.Pricing.InputPer1M, cfg.Pricing.OutputPer1M)
			r.providers[cfg.Name] = usage.New(client, r.tracker, cfg.Name)
			continue
		}
		client, err := openai.New(openai.Config{
			Endpoint:  cfg.Endpoint,
			APIKeyEnv: cfg.APIKeyEnv,
			APIKeyFunc: func() string {
				if r.keySource != nil {
					return r.keySource(cfg.Name)
				}
				return ""
			},
		})
		if err != nil {
			return nil, fmt.Errorf("provider %q: %w", cfg.Name, err)
		}
		r.tracker.SetPricing(cfg.Name, cfg.Pricing.InputPer1M, cfg.Pricing.OutputPer1M)
		r.clients[cfg.Name] = client
		r.providers[cfg.Name] = usage.New(client, r.tracker, cfg.Name)
	}
	return r, nil
}

// Resolve maps a model reference to the provider that serves it and the
// concrete model ID sent to that provider.
func (r *Registry) Resolve(ref string) (core.Provider, string, error) {
	binding, err := r.settings.Resolve(ref)
	if err != nil {
		return nil, "", err
	}
	return r.providers[binding.Provider.Name], binding.Model, nil
}

// ProviderFor reports the provider that would serve the reference, for the
// data policy check of a project: the request never leaves when the policy
// refuses the provider.
func (r *Registry) ProviderFor(ref string) (policy.ProviderInfo, error) {
	binding, err := r.settings.Resolve(ref)
	if err != nil {
		return policy.ProviderInfo{}, err
	}
	return binding.Provider.Info(), nil
}

// ProviderInfos returns the configured providers, for the resolution of the
// project data policy.
func (r *Registry) ProviderInfos() []policy.ProviderInfo {
	configs := r.settings.Providers()
	out := make([]policy.ProviderInfo, 0, len(configs))
	for _, cfg := range configs {
		out = append(out, cfg.Info())
	}
	return out
}

// SetFallbackNotifier installs a callback invoked with the original and the
// replacement reference whenever a failed request is retried on the fallback.
func (r *Registry) SetFallbackNotifier(fn func(from, to string)) { r.fallback = fn }

// Models asks the default provider for its model list.
func (r *Registry) Models(ctx context.Context) ([]string, error) {
	client, ok := r.clients[r.settings.Default()]
	if !ok || client == nil {
		return nil, errors.New("providers: у провайдера по умолчанию нет списка моделей")
	}
	return client.Models(ctx)
}

// Chat requests a whole reply, routed like ChatStream.
func (r *Registry) Chat(ctx context.Context, ref string, messages []core.Message) (string, error) {
	var acc core.Accumulator
	if err := r.ChatStream(ctx, ref, messages, nil, acc.Add); err != nil {
		return "", err
	}
	reply, err := acc.Message()
	if err != nil {
		return "", err
	}
	return reply.Content, nil
}

// ChatStream routes the reference to its provider and requests the completion.
// When the provider configured a fallback and the request fails, the fallback
// reference is tried once; a fallback that resolves to the same model is
// skipped, so a broken configuration cannot loop.
func (r *Registry) ChatStream(ctx context.Context, ref string, messages []core.Message, tools []core.ToolSpec, onEvent func(core.StreamEvent) error) error {
	return r.ChatStreamUsage(ctx, ref, messages, tools, onEvent, nil)
}

// ChatStreamUsage is ChatStream with one addition: the tokens of the attempt
// that produced the answer are reported to onUsage. It is how the orchestrator
// accounts every slot request against its budget. Fallback works exactly as in
// ChatStream; when a fallback runs, the usage of the failed attempt may be
// reported before the replacement one, and the last report wins.
func (r *Registry) ChatStreamUsage(ctx context.Context, ref string, messages []core.Message, tools []core.ToolSpec, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error {
	binding, err := r.settings.Resolve(ref)
	if err != nil {
		return err
	}
	attempt := ctx
	if directLocal(binding.Provider) {
		attempt = core.WithLocalReasoning(ctx)
	}
	err = r.chatStreamUsage(attempt, binding.Provider.Name, binding.Model, messages, tools, onEvent, onUsage)
	if err == nil || errors.Is(err, core.ErrThinkingRejected) {
		return err
	}
	fallback := strings.TrimSpace(binding.Provider.Fallback)
	if fallback == "" || fallback == ref {
		return err
	}
	alt, altErr := r.settings.Resolve(fallback)
	if altErr != nil || (alt.Provider.Name == binding.Provider.Name && alt.Model == binding.Model) {
		return err
	}
	// The data policy of the project, when one rides on the context, is
	// checked again for the fallback: a cloud fallback of a local project is
	// refused here, before the request leaves this machine.
	if check := policy.FallbackCheckFrom(ctx); check != nil {
		if policyErr := check(alt.Provider.Info()); policyErr != nil {
			return fmt.Errorf("providers: %v; резервная модель %s: %w", err, fallback, policyErr)
		}
	}
	if r.fallback != nil {
		r.fallback(ref, fallback)
	}
	if directLocal(alt.Provider) {
		ctx = core.WithLocalReasoning(ctx)
	}
	if fbErr := r.chatStreamUsage(ctx, alt.Provider.Name, alt.Model, messages, tools, onEvent, onUsage); fbErr != nil {
		return fmt.Errorf("providers: %v; fallback %s: %w", err, fallback, fbErr)
	}
	return nil
}

func directLocal(cfg resolver.ProviderConfig) bool {
	return cfg.Auth == "" && policy.IsLocalEndpoint(cfg.Endpoint)
}

func (r *Registry) LocalReasoning(ref string) bool {
	b, err := r.settings.Resolve(ref)
	return err == nil && directLocal(b.Provider)
}

// chatStreamUsage serves one request through the named provider, reporting
// exact usage when the provider supports it.
func (r *Registry) chatStreamUsage(ctx context.Context, provider, model string, messages []core.Message, tools []core.ToolSpec, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error {
	p := r.providers[provider]
	if reporter, ok := p.(usageReporter); ok {
		return reporter.ChatStreamUsage(ctx, model, messages, tools, onEvent, onUsage)
	}
	return p.ChatStream(ctx, model, messages, tools, onEvent)
}

// usageReporter is implemented by providers that report exact token usage.
type usageReporter interface {
	ChatStreamUsage(ctx context.Context, model string, messages []core.Message, tools []core.ToolSpec, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error
}

// Tracker returns the shared token accounting.
func (r *Registry) Tracker() *usage.Tracker { return r.tracker }

// UsageReport renders the accounting table; it is empty until the first
// request completes.
func (r *Registry) UsageReport() string { return usage.Format(r.tracker.Snapshot()) }

// DefaultName returns the name of the default provider.
func (r *Registry) DefaultName() string { return r.settings.Default() }

// DefaultEndpoint returns the endpoint of the default provider.
func (r *Registry) DefaultEndpoint() string { return r.settings.DefaultProvider().Endpoint }

// Alternates returns "name/model" references of the models configured for the
// providers other than the default one.
func (r *Registry) Alternates() []string {
	def := r.settings.Default()
	var refs []string
	for _, cfg := range r.settings.Providers() {
		if cfg.Name == def {
			continue
		}
		for _, model := range cfg.Models {
			refs = append(refs, cfg.Name+"/"+model)
		}
	}
	return refs
}
