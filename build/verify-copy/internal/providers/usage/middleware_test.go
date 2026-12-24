package usage

import (
	"context"
	"errors"
	"testing"

	"agentum/internal/core"
	"agentum/internal/providers/openai"
)

// fakeProvider is a minimal core.Provider. When usage is set, it also
// implements the openai client's ChatStreamUsage and reports exact counts.
type fakeProvider struct {
	text  string
	usage *openai.Usage
	err   error
	calls int
}

func (f *fakeProvider) Models(context.Context) ([]string, error) { return nil, nil }

func (f *fakeProvider) Chat(context.Context, string, []core.Message) (string, error) {
	return f.text, f.err
}

func (f *fakeProvider) ChatStream(_ context.Context, _ string, _ []core.Message, _ []core.ToolSpec, onEvent func(core.StreamEvent) error) error {
	f.calls++
	return f.stream(onEvent)
}

func (f *fakeProvider) ChatStreamUsage(_ context.Context, _ string, _ []core.Message, _ []core.ToolSpec, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error {
	f.calls++
	if f.usage != nil {
		onUsage(*f.usage)
	}
	return f.stream(onEvent)
}

func (f *fakeProvider) stream(onEvent func(core.StreamEvent) error) error {
	if f.err != nil {
		return f.err
	}
	return onEvent(core.StreamEvent{Kind: core.EventText, Text: f.text})
}

func TestMiddlewareEstimates(t *testing.T) {
	tracker := NewTracker()
	inner := &fakeProvider{text: "привет мир"}
	m := New(inner, tracker, "lan")
	messages := []core.Message{{Role: "user", Content: "вопрос"}}
	prompt := core.MessagesTokens(messages)
	if err := m.ChatStream(context.Background(), "qwen3", messages, nil, func(core.StreamEvent) error { return nil }); err != nil {
		t.Fatal(err)
	}
	entries := tracker.Snapshot()
	if len(entries) != 1 {
		t.Fatalf("entries = %+v", entries)
	}
	e := entries[0]
	if e.Provider != "lan" || e.Model != "qwen3" || e.Requests != 1 {
		t.Fatalf("entry = %+v", e)
	}
	if e.PromptTokens != prompt || e.CompletionTokens != core.EstimateTokens(inner.text) {
		t.Errorf("entry = %+v, want prompt %d completion %d", e, prompt, core.EstimateTokens(inner.text))
	}
	// The Chat path is accounted like the streamed one.
	if _, err := m.Chat(context.Background(), "qwen3", messages); err != nil {
		t.Fatal(err)
	}
	if e := tracker.Snapshot()[0]; e.Requests != 2 {
		t.Errorf("requests = %d, want 2", e.Requests)
	}
}

func TestMiddlewareExactUsage(t *testing.T) {
	tracker := NewTracker()
	inner := &fakeProvider{text: "ответ", usage: &openai.Usage{PromptTokens: 123, CompletionTokens: 45}}
	m := New(inner, tracker, "cloud")
	if err := m.ChatStream(context.Background(), "gpt-5", []core.Message{{Role: "user", Content: "?"}}, nil, func(core.StreamEvent) error { return nil }); err != nil {
		t.Fatal(err)
	}
	e := tracker.Snapshot()[0]
	if e.PromptTokens != 123 || e.CompletionTokens != 45 {
		t.Errorf("entry = %+v, want the exact usage 123/45", e)
	}
}

func TestMiddlewareRecordsFailedAttempt(t *testing.T) {
	tracker := NewTracker()
	inner := &fakeProvider{err: errors.New("сбой")}
	m := New(inner, tracker, "lan")
	messages := []core.Message{{Role: "user", Content: "вопрос"}}
	err := m.ChatStream(context.Background(), "qwen3", messages, nil, func(core.StreamEvent) error { return nil })
	if err == nil {
		t.Fatal("expected the failure to reach the caller")
	}
	e := tracker.Snapshot()[0]
	// The prompt reached the server even though the answer failed.
	if e.Requests != 1 || e.PromptTokens != core.MessagesTokens(messages) || e.CompletionTokens != 0 {
		t.Errorf("entry = %+v", e)
	}
}

func TestMiddlewarePassthrough(t *testing.T) {
	inner := &fakeProvider{text: "ответ"}
	// A middleware without a tracker records nothing and changes nothing.
	m := New(inner, nil, "lan")
	var events []core.StreamEvent
	if err := m.ChatStream(context.Background(), "qwen3", nil, nil, func(ev core.StreamEvent) error {
		events = append(events, ev)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Text != "ответ" {
		t.Errorf("events = %+v", events)
	}
}

// plainProvider is a core.Provider that never reports usage.
type plainProvider struct{ text string }

func (p plainProvider) Models(context.Context) ([]string, error) { return nil, nil }

func (p plainProvider) Chat(context.Context, string, []core.Message) (string, error) {
	return p.text, nil
}

func (p plainProvider) ChatStream(_ context.Context, _ string, _ []core.Message, _ []core.ToolSpec, onEvent func(core.StreamEvent) error) error {
	return onEvent(core.StreamEvent{Kind: core.EventText, Text: p.text})
}

func TestMiddlewareUsageReport(t *testing.T) {
	messages := []core.Message{{Role: "user", Content: "вопрос"}}
	noop := func(core.StreamEvent) error { return nil }

	// The exact counts of the wrapped provider reach the caller unchanged.
	tracker := NewTracker()
	exact := &fakeProvider{text: "ответ", usage: &openai.Usage{PromptTokens: 123, CompletionTokens: 45}}
	m := New(exact, tracker, "cloud")
	var got openai.Usage
	calls := 0
	if err := m.ChatStreamUsage(context.Background(), "gpt-5", messages, nil, noop, func(u openai.Usage) {
		got, calls = u, calls+1
	}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || got != (openai.Usage{PromptTokens: 123, CompletionTokens: 45}) {
		t.Errorf("reported %v (%d calls), want the exact 123/45 once", got, calls)
	}
	if e := tracker.Snapshot()[0]; e.PromptTokens != 123 || e.CompletionTokens != 45 {
		t.Errorf("tracker entry = %+v, want the exact usage", e)
	}

	// A provider that reports nothing is accounted by estimate.
	tracker = NewTracker()
	m = New(plainProvider{text: "привет мир"}, tracker, "lan")
	got = openai.Usage{}
	if err := m.ChatStreamUsage(context.Background(), "qwen3", messages, nil, noop, func(u openai.Usage) { got = u }); err != nil {
		t.Fatal(err)
	}
	want := openai.Usage{PromptTokens: core.MessagesTokens(messages), CompletionTokens: core.EstimateTokens("привет мир")}
	if got != want {
		t.Errorf("reported %v, want the estimate %+v", got, want)
	}

	// A failed attempt still reports what the prompt cost.
	tracker = NewTracker()
	m = New(&fakeProvider{err: errors.New("сбой")}, tracker, "lan")
	got = openai.Usage{}
	if err := m.ChatStreamUsage(context.Background(), "qwen3", messages, nil, noop, func(u openai.Usage) { got = u }); err == nil {
		t.Fatal("expected the failure to reach the caller")
	}
	if got.PromptTokens != core.MessagesTokens(messages) || got.CompletionTokens != 0 {
		t.Errorf("failed attempt reported %v", got)
	}

	// The pass-through path (no tracker) reports usage too.
	got = openai.Usage{}
	m = New(&fakeProvider{text: "ответ", usage: &openai.Usage{PromptTokens: 7, CompletionTokens: 3}}, nil, "lan")
	if err := m.ChatStreamUsage(context.Background(), "qwen3", messages, nil, noop, func(u openai.Usage) { got = u }); err != nil {
		t.Fatal(err)
	}
	if got != (openai.Usage{PromptTokens: 7, CompletionTokens: 3}) {
		t.Errorf("pass-through reported %v", got)
	}
	// A pass-through over a provider that reports nothing estimates.
	got = openai.Usage{}
	m = New(plainProvider{text: "abcd"}, nil, "lan")
	if err := m.ChatStreamUsage(context.Background(), "qwen3", nil, nil, noop, func(u openai.Usage) { got = u }); err != nil {
		t.Fatal(err)
	}
	if got.CompletionTokens != core.EstimateTokens("abcd") {
		t.Errorf("pass-through estimate reported %v", got)
	}
}
