// Package policy holds the data flow policy of a project: which providers
// may serve the slots, and whether tools that can reach the internet may
// run. The policy is checked by the core before every outgoing action —
// every model request, every fallback, every delegation, and every tool
// call — and never by the user interface alone. An absent section means the
// strictest policy: only providers whose endpoint stays on this machine or
// the local network, and no internet tools.
package policy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strings"
)

// ProviderInfo describes one configured provider for the policy check.
type ProviderInfo struct {
	// Name is the provider name used in model references, like "lan".
	Name string
	// Endpoint is the base URL of the provider API.
	Endpoint string
	// Local reports whether the provider stays on this machine or the local
	// network. It carries the explicit "local" mark of the settings when the
	// settings have one, and the endpoint classification otherwise.
	Local bool
}

// DataPolicy is the "data_policy" section of a project specification. Both
// spellings of the allow list are accepted: "allow" and the extended
// "allow_providers". The zero value is a valid, strict policy: nothing is
// explicitly allowed beyond the local providers, and no internet tool runs.
type DataPolicy struct {
	// Allow names the providers the project may use, next to the local ones.
	Allow []string `json:"allow,omitempty"`
	// DenyCloud forbids every provider whose endpoint is not local, even one
	// the allow list names: listing such a provider is a specification error.
	DenyCloud bool `json:"deny_cloud,omitempty"`
	// AllowProviders is the extended spelling of Allow; both lists are merged.
	AllowProviders []string `json:"allow_providers,omitempty"`
	// AllowInternetTools permits tools that can open a network connection,
	// like a browser or an external API client. It is false unless set.
	AllowInternetTools bool `json:"allow_internet_tools,omitempty"`
}

// Validate checks the structure of the section: every name is non-empty. The
// names themselves are checked against the configured providers when the
// policy is resolved, because only the settings know them.
func (p *DataPolicy) Validate() error {
	if p == nil {
		return nil
	}
	for _, list := range [][]string{p.Allow, p.AllowProviders} {
		for _, name := range list {
			if strings.TrimSpace(name) == "" {
				return errors.New("data_policy: empty provider name in allow")
			}
		}
	}
	return nil
}

// Effective is a DataPolicy resolved against the configured providers: the
// explicit allow list on top of the local transports. It is what the runtime
// checks against, what /policy prints, and what the policy_project_start
// event carries. A nil *Effective allows everything; projects built without
// a policy do not restrict the data flow.
type Effective struct {
	allowed   map[string]bool
	infos     map[string]ProviderInfo
	order     []string
	internet  bool
	denyCloud bool
}

// Default returns the strictest policy: only the providers whose endpoint is
// local are allowed, and no internet tool runs. It is the policy of a project
// that names no data_policy section.
func Default(providers []ProviderInfo) *Effective {
	e := &Effective{allowed: make(map[string]bool), infos: make(map[string]ProviderInfo)}
	for _, info := range providers {
		e.index(info)
	}
	return e
}

// index adds one provider to the snapshot the policy keeps.
func (e *Effective) index(info ProviderInfo) {
	if _, dup := e.infos[info.Name]; dup {
		return
	}
	e.infos[info.Name] = info
	e.order = append(e.order, info.Name)
}

// Resolve validates the section against the configured providers and returns
// the effective policy. A nil section resolves to the strictest default.
// Every error names the field it is about, so the CLI can show it as is.
func (p *DataPolicy) Resolve(providers []ProviderInfo) (*Effective, error) {
	if p == nil {
		return Default(providers), nil
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	e := &Effective{
		allowed:   make(map[string]bool),
		infos:     make(map[string]ProviderInfo, len(providers)),
		internet:  p.AllowInternetTools,
		denyCloud: p.DenyCloud,
	}
	for _, info := range providers {
		e.index(info)
	}
	for _, list := range [][]string{p.Allow, p.AllowProviders} {
		for _, name := range list {
			name = strings.TrimSpace(name)
			info, ok := e.infos[name]
			if !ok {
				return nil, fmt.Errorf("data_policy: allow names unknown provider %q; configured: %s",
					name, strings.Join(e.order, ", "))
			}
			if p.DenyCloud && !info.Local {
				return nil, fmt.Errorf("data_policy: deny_cloud forbids provider %q: its endpoint %q is not local",
					name, info.Endpoint)
			}
			e.allowed[name] = true
		}
	}
	return e, nil
}

// AllowsProvider reports whether the policy lets data flow to the provider.
// A provider is allowed when the policy names it explicitly, or when its
// endpoint stays on this machine or the local network.
func (e *Effective) AllowsProvider(info ProviderInfo) bool {
	if e == nil {
		return true
	}
	return e.allowed[info.Name] || info.Local
}

// CheckProvider reports why the policy refuses the provider, or nil when the
// provider is allowed. The message is user-facing.
func (e *Effective) CheckProvider(info ProviderInfo) error {
	if e.AllowsProvider(info) {
		return nil
	}
	name := info.Name
	if name == "" {
		name = info.Endpoint
	}
	return fmt.Errorf("политика данных: провайдер %q запрещён (адрес не локальный и не разрешён политикой проекта)", name)
}

// AllowsInternetTool reports whether tools that can reach the internet, like
// a browser or an external API client, may run.
func (e *Effective) AllowsInternetTool() bool {
	if e == nil {
		return true
	}
	return e.internet
}

// Subsumes reports whether the child policy may be delegated under this one:
// a worker inherits the policy of the project and may narrow it, but never
// widen it. The error names what the child adds, in words the CLI shows.
func (e *Effective) Subsumes(child *Effective) error {
	if e == nil || child == nil {
		return nil
	}
	names := make([]string, 0, len(child.allowed))
	for name := range child.allowed {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		info, ok := e.infos[name]
		if !ok {
			info = ProviderInfo{Name: name}
		}
		if !e.AllowsProvider(info) {
			return fmt.Errorf("политика данных: делегированная задача разрешает провайдера %q, запрещённого политикой проекта", name)
		}
	}
	if child.internet && !e.internet {
		return errors.New("политика данных: делегированная задача разрешает интернет-инструменты, запрещённые политикой проекта")
	}
	return nil
}

// Providers returns the provider index the policy was resolved against, in
// configuration order. A delegated policy is resolved against the same index,
// so a worker can never name a provider the project never configured.
func (e *Effective) Providers() []ProviderInfo {
	if e == nil {
		return nil
	}
	out := make([]ProviderInfo, 0, len(e.order))
	for _, name := range e.order {
		out = append(out, e.infos[name])
	}
	return out
}

// Describe renders the policy the way /policy, /slots, and the journal
// report it.
func (e *Effective) Describe() string {
	if e == nil {
		return "политика не задана"
	}
	var b strings.Builder
	if len(e.allowed) == 0 {
		b.WriteString("провайдеры: только локальные")
	} else {
		names := make([]string, 0, len(e.allowed))
		for name := range e.allowed {
			names = append(names, name)
		}
		sort.Strings(names)
		b.WriteString("провайдеры: " + strings.Join(names, ", ") + " (плюс локальные)")
	}
	if e.denyCloud {
		b.WriteString(" · облачные: запрещены")
	}
	if e.internet {
		b.WriteString(" · интернет-инструменты: разрешены")
	} else {
		b.WriteString(" · интернет-инструменты: запрещены")
	}
	return b.String()
}

// IsLocalEndpoint reports whether the endpoint of a provider stays on this
// machine or the local network: a loopback or private address, the localhost
// name, or a .local name. Anything else — a public address or a public host
// name — is treated as the cloud, because the policy must be strict by
// default.
func IsLocalEndpoint(rawurl string) bool {
	u, err := url.Parse(strings.TrimSpace(rawurl))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case host == "":
		return false
	case host == "localhost", strings.HasSuffix(host, ".local"):
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		// A public host name is treated as the cloud: the policy cannot tell
		// where it leads without a name resolution it must not perform.
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

// FallbackCheck gates a fallback attempt of a request. It receives the
// provider the fallback would use and reports why the data policy refuses
// it, or nil when the fallback may run.
type FallbackCheck func(info ProviderInfo) error

type checkerKey struct{}

// WithFallbackCheck attaches the gate to the context of one request, so the
// provider router checks the fallback against the policy of the project that
// owns the request.
func WithFallbackCheck(ctx context.Context, check FallbackCheck) context.Context {
	return context.WithValue(ctx, checkerKey{}, check)
}

// FallbackCheckFrom returns the gate attached to the context, or nil when the
// request carries no policy.
func FallbackCheckFrom(ctx context.Context) FallbackCheck {
	check, _ := ctx.Value(checkerKey{}).(FallbackCheck)
	return check
}
