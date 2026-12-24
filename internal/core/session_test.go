package core

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeProvider replays scripted fragments and records every request.
type fakeProvider struct {
	replies  [][]StreamEvent
	errs     []error
	mu       sync.Mutex
	requests []recorded
}

// recorded is one request seen by the provider.
type recorded struct {
	Messages []Message
	Tools    []ToolSpec
}

func (p *fakeProvider) Models(context.Context) ([]string, error) { return []string{"demo"}, nil }

func (p *fakeProvider) Chat(ctx context.Context, _ string, messages []Message) (string, error) {
	var acc Accumulator
	if err := p.serve(ctx, messages, nil, acc.Add); err != nil {
		return "", err
	}
	reply, err := acc.Message()
	return reply.Content, err
}

func (p *fakeProvider) ChatStream(ctx context.Context, _ string, messages []Message, tools []ToolSpec, onEvent func(StreamEvent) error) error {
	return p.serve(ctx, messages, tools, onEvent)
}

func (p *fakeProvider) serve(ctx context.Context, messages []Message, tools []ToolSpec, emit func(StreamEvent) error) error {
	p.mu.Lock()
	p.requests = append(p.requests, recorded{Messages: append([]Message(nil), messages...), Tools: tools})
	index := len(p.requests) - 1
	p.mu.Unlock()
	if index < len(p.errs) && p.errs[index] != nil {
		return p.errs[index]
	}
	if index >= len(p.replies) {
		return errors.New("fake: no scripted reply")
	}
	for _, ev := range p.replies[index] {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := emit(ev); err != nil {
			return err
		}
	}
	return nil
}

func (p *fakeProvider) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.requests)
}

func TestSessionRunImages(t *testing.T) {
	p := &fakeProvider{replies: [][]StreamEvent{
		{{Kind: EventText, Text: "вижу"}, {Kind: EventDone, FinishReason: "stop"}},
	}}
	s := NewSession(p, "demo")
	reply, err := s.RunImages(context.Background(), "что на картинке", []string{"data:image/png;base64,AA"})
	if err != nil || reply != "вижу" {
		t.Fatalf("RunImages() = %q, %v", reply, err)
	}
	got := p.requests[0].Messages
	if len(got) != 1 || got[0].Role != "user" || got[0].Content != "что на картинке" {
		t.Fatalf("request messages = %+v", got)
	}
	if len(got[0].Images) != 1 || got[0].Images[0] != "data:image/png;base64,AA" {
		t.Errorf("images = %+v, want the one data URL", got[0].Images)
	}
	// The images survive in the history, so the next turn still sees them.
	history := s.History()
	if len(history) != 2 || len(history[0].Images) != 1 {
		t.Errorf("history = %+v, want the question kept with its image", history)
	}
	// The wire form sends the image as a content part.
	data, err := json.Marshal(history[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "image_url") {
		t.Errorf("wire = %s, want the image_url part", data)
	}
}

func TestSessionSend(t *testing.T) {
	p := &fakeProvider{replies: [][]StreamEvent{{{Kind: EventText, Text: "привет"}}}}
	s := NewSession(p, "demo")
	reply, err := s.Send(context.Background(), "вопрос")
	if err != nil || reply != "привет" {
		t.Fatalf("Send() = %q, %v", reply, err)
	}
	want := []Message{{Role: "user", Content: "вопрос"}, {Role: "assistant", Content: "привет"}}
	if got := s.History(); !reflect.DeepEqual(got, want) {
		t.Errorf("History() = %+v, want %+v", got, want)
	}
	if got := p.requests[0].Messages; !reflect.DeepEqual(got, []Message{{Role: "user", Content: "вопрос"}}) {
		t.Errorf("request messages = %+v", got)
	}
	if got := p.requests[0].Tools; len(got) != 0 {
		t.Errorf("Send offered tools %+v", got)
	}
}

func TestSessionRunToolLoop(t *testing.T) {
	registry := NewToolRegistry()
	if err := registry.Register(&fakeTool{name: "echo", output: "эхо"}); err != nil {
		t.Fatal(err)
	}
	p := &fakeProvider{replies: [][]StreamEvent{
		{ // A tool call whose arguments arrive in pieces.
			{Kind: EventToolCall, Index: 0, ID: "call_1", Name: "echo"},
			{Kind: EventToolCall, Index: 0, Arguments: `{"text":"м`},
			{Kind: EventToolCall, Index: 0, Arguments: `ир"}`},
			{Kind: EventDone, FinishReason: "tool_calls"},
		},
		{{Kind: EventText, Text: "готово"}, {Kind: EventDone, FinishReason: "stop"}},
	}}
	s := NewSession(p, "demo").SetTools(registry).SetSystem("инструкция")
	var seen []StreamKind
	s.SetObserver(func(ev StreamEvent) error {
		seen = append(seen, ev.Kind)
		return nil
	})
	reply, err := s.Run(context.Background(), "сделай")
	if err != nil || reply != "готово" {
		t.Fatalf("Run() = %q, %v", reply, err)
	}
	if p.count() != 2 {
		t.Fatalf("provider called %d times, want 2", p.count())
	}
	if len(p.requests[0].Tools) != 1 || p.requests[0].Tools[0].Function.Name != "echo" {
		t.Errorf("request tools = %+v", p.requests[0].Tools)
	}
	// The second request carries the system prompt, the question, the assistant
	// call, and the tool result, in that order.
	want := []Message{
		{Role: "system", Content: "инструкция"},
		{Role: "user", Content: "сделай"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "call_1", Name: "echo", Arguments: json.RawMessage(`{"text":"мир"}`)}}},
		{Role: "tool", ToolCallID: "call_1", Content: "эхо"},
	}
	if got := p.requests[1].Messages; !reflect.DeepEqual(got, want) {
		t.Errorf("second request:\n got %+v\nwant %+v", got, want)
	}
	// The observer also sees the tool result the session reports after the
	// tool ran, between the two model streams.
	if want := []StreamKind{EventToolCall, EventToolCall, EventToolCall, EventDone, EventToolResult, EventText, EventDone}; !reflect.DeepEqual(seen, want) {
		t.Errorf("observer saw %v, want %v", seen, want)
	}
	if history := s.History(); len(history) != 4 || history[2].Role != "tool" || history[2].ToolCallID != "call_1" {
		t.Errorf("History() = %+v", history)
	}
}

// barrier coordinates the tools of a test: every tool waits until all of them
// have started, which only happens when the calls run in parallel.
type barrier struct {
	peers int
	mu    sync.Mutex
	seen  int
	ready chan struct{}
}

func (b *barrier) wait(ctx context.Context) error {
	b.mu.Lock()
	b.seen++
	last := b.seen == b.peers
	b.mu.Unlock()
	if last {
		close(b.ready)
	}
	select {
	case <-b.ready:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// barrierTool reports its name once the barrier released every peer.
type barrierTool struct {
	name    string
	barrier *barrier
}

func (t *barrierTool) Name() string        { return t.name }
func (t *barrierTool) Description() string { return "барьер" }
func (t *barrierTool) Parameters() map[string]any {
	return map[string]any{"type": "object"}
}

func (t *barrierTool) Run(ctx context.Context, _ json.RawMessage) (string, error) {
	if err := t.barrier.wait(ctx); err != nil {
		return "", err
	}
	return t.name, nil
}

func TestSessionRunParallelTools(t *testing.T) {
	shared := &barrier{peers: 2, ready: make(chan struct{})}
	registry := NewToolRegistry()
	for _, name := range []string{"first", "second"} {
		tool := &barrierTool{name: name, barrier: shared}
		if err := registry.Register(tool); err != nil {
			t.Fatal(err)
		}
	}
	p := &fakeProvider{replies: [][]StreamEvent{
		{
			{Kind: EventToolCall, Index: 0, ID: "a", Name: "first"},
			{Kind: EventToolCall, Index: 1, ID: "b", Name: "second"},
		},
		{{Kind: EventText, Text: "оба готовы"}},
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s := NewSession(p, "demo").SetTools(registry)
	reply, err := s.Run(ctx, "запусти")
	if err != nil || reply != "оба готовы" {
		t.Fatalf("Run() = %q, %v", reply, err)
	}
	want := []Message{
		{Role: "tool", ToolCallID: "a", Content: "first"},
		{Role: "tool", ToolCallID: "b", Content: "second"},
	}
	got := p.requests[1].Messages
	if len(got) != len(want)+2 || !reflect.DeepEqual(got[len(got)-2:], want) {
		t.Errorf("request = %+v, want the two tool results %+v at its end", got, want)
	}
}

func TestSessionRunStepLimit(t *testing.T) {
	registry := NewToolRegistry()
	if err := registry.Register(&fakeTool{name: "echo", output: "эхо"}); err != nil {
		t.Fatal(err)
	}
	call := []StreamEvent{{Kind: EventToolCall, Index: 0, ID: "x", Name: "echo"}}
	p := &fakeProvider{replies: [][]StreamEvent{call, call, call, call, call}}
	s := NewSession(p, "demo").SetTools(registry).SetLimits(3, 0)
	if _, err := s.Run(context.Background(), "зациклиться"); !errors.Is(err, ErrStepLimit) {
		t.Fatalf("Run() error = %v, want %v", err, ErrStepLimit)
	}
	if p.count() != 3 {
		t.Errorf("provider called %d times, want 3", p.count())
	}
	if history := s.History(); len(history) != 0 {
		t.Errorf("a stopped run must not touch history, got %+v", history)
	}
	if fresh := NewSession(p, "demo"); fresh.maxSteps != DefaultMaxSteps {
		t.Errorf("default steps = %d, want %d", fresh.maxSteps, DefaultMaxSteps)
	}
}

func TestSessionRunFailures(t *testing.T) {
	boom := errors.New("сервер недоступен")
	p := &fakeProvider{replies: [][]StreamEvent{{{Kind: EventText, Text: "текст"}}}, errs: []error{boom}}
	if _, err := NewSession(p, "demo").Run(context.Background(), "вопрос"); !errors.Is(err, boom) {
		t.Errorf("Run() error = %v, want %v", err, boom)
	}
	if got := p.count(); got != 1 {
		t.Errorf("provider called %d times", got)
	}
	// A stream without fragments is reported instead of an empty answer.
	silent := &fakeProvider{replies: [][]StreamEvent{nil}}
	session := NewSession(silent, "demo")
	if _, err := session.Run(context.Background(), "вопрос"); !errors.Is(err, ErrEmpty) {
		t.Errorf("Run() error = %v, want %v", err, ErrEmpty)
	}
	if got := session.History(); len(got) != 0 {
		t.Errorf("history = %+v, want empty", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	canceled := &fakeProvider{replies: [][]StreamEvent{{{Kind: EventText, Text: "a"}}}}
	if _, err := NewSession(canceled, "demo").Run(ctx, "вопрос"); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled Run() error = %v", err)
	}
	// An observer error aborts the request as well.
	observerErr := errors.New("вывод закрыт")
	watcher := NewSession(&fakeProvider{replies: [][]StreamEvent{{{Kind: EventText, Text: "a"}}}}, "demo")
	watcher.SetObserver(func(StreamEvent) error { return observerErr })
	if _, err := watcher.Run(context.Background(), "вопрос"); !errors.Is(err, observerErr) {
		t.Errorf("Run() error = %v, want %v", err, observerErr)
	}
	if got := watcher.History(); len(got) != 0 {
		t.Errorf("history after an observer error = %+v", got)
	}
}

func TestSessionRunUnknownTool(t *testing.T) {
	registry := NewToolRegistry()
	if err := registry.Register(&fakeTool{name: "echo", output: "эхо"}); err != nil {
		t.Fatal(err)
	}
	p := &fakeProvider{replies: [][]StreamEvent{
		{{Kind: EventToolCall, Index: 0, ID: "a", Name: "nosuch", Arguments: `{}`}},
		{{Kind: EventText, Text: "инструмента нет"}},
	}}
	s := NewSession(p, "demo").SetTools(registry)
	reply, err := s.Run(context.Background(), "вызови")
	if err != nil || reply != "инструмента нет" {
		t.Fatalf("Run() = %q, %v", reply, err)
	}
	result := p.requests[1].Messages[2]
	if result.Role != "tool" || !strings.Contains(result.Content, "unknown tool") {
		t.Errorf("tool result = %+v, want the error reported back to the model", result)
	}
}

func TestSessionRunUsesWindow(t *testing.T) {
	p := &fakeProvider{replies: [][]StreamEvent{
		{{Kind: EventText, Text: "ответ 1"}},
		{{Kind: EventText, Text: "ответ 2"}},
		{{Kind: EventText, Text: "ответ 3"}},
	}}
	prompts := []string{strings.Repeat("a", 400), strings.Repeat("b", 400), strings.Repeat("c", 400)}
	s := NewSession(p, "demo").SetSystem("инструкция").SetLimits(0, 120)
	for i, prompt := range prompts {
		if _, err := s.Run(context.Background(), prompt); err != nil {
			t.Fatalf("Run(%d): %v", i, err)
		}
	}
	want := []Message{{Role: "system", Content: "инструкция"}, {Role: "user", Content: prompts[2]}}
	if got := p.requests[2].Messages; !reflect.DeepEqual(got, want) {
		t.Errorf("window = %+v, want %+v", got, want)
	}
	if got := MessagesTokens(want); got > 120 {
		t.Errorf("window is %d tokens, over the 120 token budget", got)
	}
	// The history itself keeps every question.
	if got := len(s.History()); got != 6 {
		t.Errorf("History() has %d messages, want 6", got)
	}
}

func TestSessionSetHistory(t *testing.T) {
	p := &fakeProvider{replies: [][]StreamEvent{
		{{Kind: EventText, Text: "продолжаю"}},
	}}
	s := NewSession(p, "demo")
	restored := []Message{
		{Role: "user", Content: "раньше"},
		{Role: "assistant", Content: "отвечал", Images: []string{"data:image/png;base64,AA"}},
	}
	s.SetHistory(restored)
	if got := s.History(); !reflect.DeepEqual(got, restored) {
		t.Errorf("History() = %+v, want %+v", got, restored)
	}
	// The history is copied: changing the source does not touch the session.
	restored[0].Content = "подмена"
	if s.History()[0].Content != "раньше" {
		t.Error("SetHistory exposed its slice")
	}
	// The next request continues from the restored place.
	if _, err := s.Run(context.Background(), "дальше"); err != nil {
		t.Fatal(err)
	}
	got := p.requests[0].Messages
	if len(got) != 3 || got[0].Role != "user" || got[0].Content != "раньше" || got[2].Content != "дальше" {
		t.Errorf("request messages = %+v", got)
	}
	if len(s.History()) != 4 {
		t.Errorf("history has %d messages, want 4", len(s.History()))
	}
}

// injectTool hands a message to the session inbox while the agent loop runs,
// standing in for a steering message that arrives from another goroutine.
type injectTool struct {
	session func() *Session
	text    string
}

func (t *injectTool) Name() string        { return "work" }
func (t *injectTool) Description() string { return "работа" }
func (t *injectTool) Parameters() map[string]any {
	return map[string]any{"type": "object"}
}

func (t *injectTool) Run(context.Context, json.RawMessage) (string, error) {
	t.session().Inject(t.text)
	return "готово", nil
}

// TestSessionRunInject checks the steering path: a message injected while a
// step runs joins the history after the tool phase, and the next model call
// sees it as a user message.
func TestSessionRunInject(t *testing.T) {
	p := &fakeProvider{replies: [][]StreamEvent{
		{
			{Kind: EventToolCall, Index: 0, ID: "a", Name: "work", Arguments: `{}`},
			{Kind: EventDone, FinishReason: "tool_calls"},
		},
		{{Kind: EventText, Text: "учёл"}},
	}}
	registry := NewToolRegistry()
	session := NewSession(p, "demo").SetTools(registry)
	tool := &injectTool{session: func() *Session { return session }, text: "уточнение на середине"}
	if err := registry.Register(tool); err != nil {
		t.Fatal(err)
	}
	reply, err := session.Run(context.Background(), "работай")
	if err != nil || reply != "учёл" {
		t.Fatalf("Run() = %q, %v", reply, err)
	}
	// The second request carries the injected message as a user turn right
	// after the tool result.
	want := []Message{
		{Role: "user", Content: "работай"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "a", Name: "work", Arguments: json.RawMessage(`{}`)}}},
		{Role: "tool", ToolCallID: "a", Content: "готово"},
		{Role: "user", Content: "уточнение на середине"},
	}
	if got := p.requests[1].Messages; !reflect.DeepEqual(got, want) {
		t.Errorf("second request:\n got %+v\nwant %+v", got, want)
	}
	if left := session.PendingMessages(); len(left) != 0 {
		t.Errorf("the inbox still holds %q after the drain", left)
	}
}

// TestSessionInbox checks the inbox contract: blank messages are refused,
// pending ones are reported in order, and ClearInbox drops them so a message
// never colours a later run.
func TestSessionInbox(t *testing.T) {
	p := &fakeProvider{replies: [][]StreamEvent{
		{{Kind: EventText, Text: "ок"}},
	}}
	s := NewSession(p, "demo")
	if s.Inject("   ") {
		t.Error("Inject accepted a blank message")
	}
	if !s.Inject("первое") || !s.Inject("второе") {
		t.Error("Inject refused a message")
	}
	if got := s.PendingMessages(); len(got) != 2 || got[0] != "первое" || got[1] != "второе" {
		t.Errorf("PendingMessages() = %q, want the two messages in order", got)
	}
	s.ClearInbox()
	if got := s.PendingMessages(); len(got) != 0 {
		t.Errorf("ClearInbox left %q", got)
	}
	// The cleared inbox does not reach the next run.
	if _, err := s.Run(context.Background(), "вопрос"); err != nil {
		t.Fatal(err)
	}
	if got := p.requests[0].Messages; len(got) != 1 || got[0].Content != "вопрос" {
		t.Errorf("request = %+v, want only the question", got)
	}
}
