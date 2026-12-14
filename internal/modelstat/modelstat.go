// Package modelstat probes the model servers behind the configured providers
// and reports the health of every model reference: Online when the server
// answers and lists the model, Steady when the server answers but the model
// is not in its list, Offline when the server does not answer. The interface
// shows the result on the role cards; the probes run in the background, so a
// request never waits for a network call.
package modelstat

import (
	"context"
	"sort"
	"sync"
	"time"

	"agentum/internal/core"
)

const (
	// DefaultInterval is how often the background loop re-probes the models.
	DefaultInterval = 15 * time.Second
	// DefaultTimeout bounds one probe round against a slow or hung server.
	DefaultTimeout = 4 * time.Second
)

// State is the health of one model reference.
type State int

const (
	// StateUnknown means no probe ran for the reference yet.
	StateUnknown State = iota
	// StateOnline means the server answered and lists the model.
	StateOnline
	// StateSteady means the server answered but does not list the model; it
	// may still load on first use, so the reference is not dead.
	StateSteady
	// StateOffline means the server did not answer or the reference does not
	// resolve.
	StateOffline
)

// String renders the state as the interface word; StateUnknown is empty.
func (s State) String() string {
	switch s {
	case StateOnline:
		return "online"
	case StateSteady:
		return "steady"
	case StateOffline:
		return "offline"
	default:
		return ""
	}
}

// Entry is the last probe result of one model reference.
type Entry struct {
	State State
	// Model is the concrete model ID the reference resolves to.
	Model string
	// Detail is a short note for the card tooltip: the server error, or the
	// fact that the model is not in its list.
	Detail string
	At     time.Time
}

// Resolver maps a model reference to the provider that serves it; the
// providers.Registry satisfies it.
type Resolver interface {
	Resolve(ref string) (core.Provider, string, error)
}

// Checker probes model references in the background and caches the results.
// It is safe for concurrent use.
type Checker struct {
	resolve  Resolver
	interval time.Duration
	timeout  time.Duration

	mu      sync.Mutex
	refs    map[string]struct{}
	entries map[string]Entry
	cancel  context.CancelFunc
}

// New builds a checker over one resolver. Zero interval or timeout fall back
// to the defaults.
func New(resolve Resolver, interval, timeout time.Duration) *Checker {
	if interval <= 0 {
		interval = DefaultInterval
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &Checker{
		resolve:  resolve,
		interval: interval,
		timeout:  timeout,
		refs:     make(map[string]struct{}),
		entries:  make(map[string]Entry),
	}
}

// Start begins the background probe loop. Calling it twice is a no-op.
func (c *Checker) Start() {
	c.mu.Lock()
	if c.cancel != nil {
		c.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	c.mu.Unlock()
	go c.loop(ctx)
}

// Stop halts the background loop. Stopping twice is a no-op.
func (c *Checker) Stop() {
	c.mu.Lock()
	cancel := c.cancel
	c.cancel = nil
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// loop probes right away and then every interval until the context ends.
func (c *Checker) loop(ctx context.Context) {
	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()
	for {
		c.ProbeNow(c.refList())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// SetRefs refreshes the set of references to probe. References that appear
// are probed right away in the background; references that disappear stop
// being tracked and drop out of the cache.
func (c *Checker) SetRefs(refs []string) {
	c.mu.Lock()
	fresh := false
	for _, ref := range refs {
		if ref == "" {
			continue
		}
		if _, ok := c.refs[ref]; !ok {
			c.refs[ref] = struct{}{}
			fresh = true
		}
	}
	for ref := range c.refs {
		if !has(refs, ref) {
			delete(c.refs, ref)
		}
	}
	// The cache mirrors the tracked set: a probe result of a reference that
	// is no longer tracked is dropped, even if it was stored by ProbeNow.
	for ref := range c.entries {
		if !has(refs, ref) {
			delete(c.entries, ref)
		}
	}
	c.mu.Unlock()
	if fresh {
		go c.ProbeNow(c.refList())
	}
}

// refList returns the tracked references in a stable order.
func (c *Checker) refList() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.refs))
	for ref := range c.refs {
		out = append(out, ref)
	}
	sort.Strings(out)
	return out
}

// ProbeNow resolves and checks the given references right now, updating the
// cache. It is what the background loop runs and what a test calls to get a
// deterministic result. References sharing one provider are checked with a
// single list request.
func (c *Checker) ProbeNow(refs []string) {
	type binding struct {
		ref   string
		model string
	}
	groups := map[core.Provider][]binding{}
	order := []core.Provider{}
	for _, ref := range refs {
		provider, model, err := c.resolve.Resolve(ref)
		if err != nil {
			c.set(ref, Entry{State: StateOffline, Detail: err.Error(), At: time.Now()})
			continue
		}
		if _, ok := groups[provider]; !ok {
			order = append(order, provider)
		}
		groups[provider] = append(groups[provider], binding{ref: ref, model: model})
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	defer cancel()
	for _, provider := range order {
		models, err := provider.Models(ctx)
		for _, b := range groups[provider] {
			switch {
			case err != nil:
				c.set(b.ref, Entry{State: StateOffline, Model: b.model, Detail: err.Error(), At: time.Now()})
			case len(models) == 0:
				c.set(b.ref, Entry{State: StateSteady, Model: b.model, Detail: "Сервер доступен, список моделей пуст. Загрузите модель на сервере", At: time.Now()})
			case contains(models, b.model):
				c.set(b.ref, Entry{State: StateOnline, Model: b.model, At: time.Now()})
			default:
				c.set(b.ref, Entry{State: StateSteady, Model: b.model, Detail: "модель не в списке сервера", At: time.Now()})
			}
		}
	}
}

// Snapshot returns the cached entries of the given references; references
// that were never probed are absent.
func (c *Checker) Snapshot(refs []string) map[string]Entry {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]Entry, len(refs))
	for _, ref := range refs {
		if e, ok := c.entries[ref]; ok {
			out[ref] = e
		}
	}
	return out
}

// set stores one probe result.
func (c *Checker) set(ref string, e Entry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[ref] = e
}

// has reports whether the list contains the value.
func has(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// contains reports whether the model list holds the ID.
func contains(list []string, id string) bool { return has(list, id) }
