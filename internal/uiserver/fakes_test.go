package uiserver

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"agentum/internal/core"
	"agentum/internal/policy"
	"agentum/internal/providers/openai"
)

// fakeResolver routes model references to providers, like the registry does.
type fakeResolver map[string]core.Provider

func (r fakeResolver) Resolve(ref string) (core.Provider, string, error) {
	p, ok := r[ref]
	if !ok {
		return nil, "", fmt.Errorf("fake: unknown model %q", ref)
	}
	return p, ref, nil
}

// ProviderFor reports a local provider for every known reference: the fakes of
// the interface tests never carry a data policy.
func (r fakeResolver) ProviderFor(ref string) (policy.ProviderInfo, error) {
	if _, ok := r[ref]; !ok {
		return policy.ProviderInfo{}, fmt.Errorf("fake: unknown model %q", ref)
	}
	return policy.ProviderInfo{Name: ref, Endpoint: "http://127.0.0.1:1/v1", Local: true}, nil
}

// usageReporter is implemented by providers that report exact token usage.
type usageReporter interface {
	ChatStreamUsage(ctx context.Context, model string, messages []core.Message, tools []core.ToolSpec, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error
}

func (r fakeResolver) ChatStreamUsage(ctx context.Context, ref string, messages []core.Message, tools []core.ToolSpec, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error {
	p, ok := r[ref]
	if !ok {
		_, _, err := r.Resolve(ref)
		return err
	}
	if reporter, ok := p.(usageReporter); ok {
		return reporter.ChatStreamUsage(ctx, ref, messages, tools, onEvent, onUsage)
	}
	return p.ChatStream(ctx, ref, messages, tools, onEvent)
}

// fakeProvider scripts streamed replies. The gate, when set, holds every request
// until it is released, so a test can keep one question in flight. The recorded
// requests let a test read the messages the provider saw, images included.
type fakeProvider struct {
	replies [][]core.StreamEvent
	gate    chan struct{}

	mu       sync.Mutex
	calls    int
	requests []recordedRequest
}

// recordedRequest is one set of messages the fake provider served.
type recordedRequest struct {
	Messages []core.Message
}

func (p *fakeProvider) Models(context.Context) ([]string, error) { return []string{"demo"}, nil }

func (p *fakeProvider) Chat(ctx context.Context, _ string, messages []core.Message) (string, error) {
	var acc core.Accumulator
	if err := p.serve(ctx, messages, acc.Add, nil); err != nil {
		return "", err
	}
	reply, err := acc.Message()
	if err != nil {
		return "", err
	}
	return reply.Content, nil
}

func (p *fakeProvider) ChatStream(ctx context.Context, _ string, messages []core.Message, _ []core.ToolSpec, onEvent func(core.StreamEvent) error) error {
	return p.serve(ctx, messages, onEvent, nil)
}

func (p *fakeProvider) ChatStreamUsage(ctx context.Context, _ string, messages []core.Message, _ []core.ToolSpec, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error {
	return p.serve(ctx, messages, onEvent, onUsage)
}

func (p *fakeProvider) serve(ctx context.Context, messages []core.Message, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error {
	p.mu.Lock()
	index := p.calls
	p.calls++
	p.requests = append(p.requests, recordedRequest{Messages: append([]core.Message(nil), messages...)})
	p.mu.Unlock()
	if p.gate != nil {
		select {
		case <-p.gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if index >= len(p.replies) {
		return errors.New("fake: no scripted reply")
	}
	for _, ev := range p.replies[index] {
		if err := ctx.Err(); err != nil {
			return err
		}
		if onEvent != nil {
			if err := onEvent(ev); err != nil {
				return err
			}
		}
	}
	return nil
}

// count returns how many requests the provider served.
func (p *fakeProvider) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

// textEvents scripts a plain answer split into fragments.
func textEvents(texts ...string) []core.StreamEvent {
	out := make([]core.StreamEvent, 0, len(texts)+1)
	for _, text := range texts {
		out = append(out, core.StreamEvent{Kind: core.EventText, Text: text})
	}
	return append(out, core.StreamEvent{Kind: core.EventDone, FinishReason: "stop"})
}

// toolCallEvent scripts one request to a tool.
func toolCallEvent(id, name, args string) []core.StreamEvent {
	return []core.StreamEvent{
		{Kind: core.EventToolCall, Index: 0, ID: id, Name: name, Arguments: args},
		{Kind: core.EventDone, FinishReason: "tool_calls"},
	}
}
