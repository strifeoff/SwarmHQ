package modelstat

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"agentum/internal/core"
)

// fakeProvider is a core.Provider with a scripted model list; failFirst makes
// the first N list calls fail, so a test can watch the probe loop recover.
type fakeProvider struct {
	models    []string
	err       error
	failFirst int

	mu    sync.Mutex
	calls int
}

func (p *fakeProvider) Models(context.Context) ([]string, error) {
	p.mu.Lock()
	p.calls++
	failed := p.calls <= p.failFirst
	p.mu.Unlock()
	if failed {
		return nil, errors.New("connection refused")
	}
	return p.models, p.err
}

func (p *fakeProvider) Chat(context.Context, string, []core.Message) (string, error) {
	return "", nil
}

func (p *fakeProvider) ChatStream(context.Context, string, []core.Message, []core.ToolSpec, func(core.StreamEvent) error) error {
	return nil
}

func (p *fakeProvider) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

// fakeResolver maps a reference to a provider and the concrete model ID.
type fakeResolver map[string]struct {
	provider core.Provider
	model    string
}

func (r fakeResolver) Resolve(ref string) (core.Provider, string, error) {
	e, ok := r[ref]
	if !ok {
		return nil, "", errors.New("fake: unknown model " + ref)
	}
	return e.provider, e.model, nil
}

func TestStateString(t *testing.T) {
	cases := map[State]string{
		StateOnline:  "online",
		StateSteady:  "steady",
		StateOffline: "offline",
		StateUnknown: "",
	}
	for state, want := range cases {
		if got := state.String(); got != want {
			t.Errorf("State(%d).String() = %q, want %q", state, got, want)
		}
	}
}

func TestProbeNow(t *testing.T) {
	online := &fakeProvider{models: []string{"qwen3", "llama3"}}
	steadyless := &fakeProvider{models: []string{"other"}}
	broken := &fakeProvider{err: errors.New("connection refused")}
	resolver := fakeResolver{
		"lan/qwen3":  {provider: online, model: "qwen3"},
		"lan/gone":   {provider: online, model: "gone"},
		"lan/other":  {provider: steadyless, model: "other"},
		"lan/dead":   {provider: broken, model: "dead"},
		"lan/absent": {provider: broken, model: "absent"},
	}
	c := New(resolver, 0, time.Second)
	c.ProbeNow([]string{"lan/qwen3", "lan/gone", "lan/other", "lan/dead", "unknown/ref"})

	states := c.Snapshot([]string{"lan/qwen3", "lan/gone", "lan/other", "lan/dead", "unknown/ref", "never/probed"})
	if got := states["lan/qwen3"].State; got != StateOnline {
		t.Errorf("lan/qwen3 = %v, want online", got)
	}
	if got := states["lan/gone"].State; got != StateSteady {
		t.Errorf("lan/gone = %v, want steady", got)
	}
	if got := states["lan/gone"].Detail; got == "" {
		t.Error("the steady entry must carry a detail note")
	}
	if got := states["lan/other"].State; got != StateOnline {
		t.Errorf("lan/other = %v, want online", got)
	}
	if got := states["lan/dead"].State; got != StateOffline {
		t.Errorf("lan/dead = %v, want offline", got)
	}
	if got := states["unknown/ref"].State; got != StateOffline {
		t.Errorf("unknown/ref = %v, want offline", got)
	}
	if _, ok := states["never/probed"]; ok {
		t.Error("a reference that was never probed must be absent")
	}
}

func TestProbeNowGroupsProvider(t *testing.T) {
	provider := &fakeProvider{models: []string{"a", "b"}}
	resolver := fakeResolver{
		"lan/a": {provider: provider, model: "a"},
		"lan/b": {provider: provider, model: "b"},
	}
	c := New(resolver, 0, time.Second)
	c.ProbeNow([]string{"lan/a", "lan/b"})
	if got := provider.callCount(); got != 1 {
		t.Errorf("provider.Models called %d times, want 1 for two references", got)
	}
	states := c.Snapshot([]string{"lan/a", "lan/b"})
	if states["lan/a"].State != StateOnline || states["lan/b"].State != StateOnline {
		t.Errorf("states = %+v", states)
	}
}

func TestSetRefsDropsGone(t *testing.T) {
	provider := &fakeProvider{models: []string{"a"}}
	resolver := fakeResolver{"lan/a": {provider: provider, model: "a"}}
	c := New(resolver, 0, time.Second)
	c.ProbeNow([]string{"lan/a"})
	if _, ok := c.Snapshot([]string{"lan/a"})["lan/a"]; !ok {
		t.Fatal("the entry must exist after ProbeNow")
	}
	c.SetRefs(nil)
	if _, ok := c.Snapshot([]string{"lan/a"})["lan/a"]; ok {
		t.Error("a reference removed by SetRefs must drop out of the cache")
	}
}

func TestSetRefsProbesFresh(t *testing.T) {
	provider := &fakeProvider{models: []string{"a"}}
	resolver := fakeResolver{"lan/a": {provider: provider, model: "a"}}
	c := New(resolver, 0, time.Second)
	c.SetRefs([]string{"lan/a"})
	// The fresh reference is probed in the background; wait for the result.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := c.Snapshot([]string{"lan/a"})["lan/a"]; ok {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("SetRefs never probed the fresh reference")
}

func TestStartStop(t *testing.T) {
	// The server refuses at first and recovers: the loop must flip the state
	// from offline to online on a later tick, not only on the first probe.
	provider := &fakeProvider{models: []string{"a"}, failFirst: 1}
	resolver := fakeResolver{"lan/a": {provider: provider, model: "a"}}
	c := New(resolver, 10*time.Millisecond, time.Second)
	c.SetRefs([]string{"lan/a"})
	c.Start()
	c.Start() // twice is a no-op
	deadline := time.Now().Add(3 * time.Second)
	sawOnline := false
	for time.Now().Before(deadline) {
		if e, ok := c.Snapshot([]string{"lan/a"})["lan/a"]; ok && e.State == StateOnline {
			sawOnline = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	c.Stop()
	c.Stop() // stopping twice is a no-op
	if !sawOnline {
		t.Fatal("the probe loop never recovered to online")
	}
}
