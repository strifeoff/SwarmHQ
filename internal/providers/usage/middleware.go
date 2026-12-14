// This file wraps a provider so that every request is accounted: the exact
// token counts when the server reports them, a rough estimate otherwise.
package usage

import (
	"context"
	"strings"

	"agentum/internal/core"
	"agentum/internal/providers/openai"
)

// usageReporter is implemented by clients that report exact token usage. The
// *openai.Client satisfies it; any other provider is accounted by estimate.
type usageReporter interface {
	ChatStreamUsage(ctx context.Context, model string, messages []core.Message, tools []core.ToolSpec, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error
}

// Middleware accounts the requests of one provider around core.Provider.
type Middleware struct {
	inner    core.Provider
	tracker  *Tracker
	provider string
}

// New wraps a provider and records every request under the given provider
// name in the tracker.
func New(inner core.Provider, tracker *Tracker, provider string) *Middleware {
	return &Middleware{inner: inner, tracker: tracker, provider: provider}
}

func (m *Middleware) ContextSize(id string) int {
	if catalog, ok := m.inner.(interface{ ContextSize(string) int }); ok {
		return catalog.ContextSize(id)
	}
	return 0
}

// Models forwards the model list of the wrapped provider.
func (m *Middleware) Models(ctx context.Context) ([]string, error) {
	return m.inner.Models(ctx)
}

// Chat requests a whole reply through ChatStream, so buffered requests are
// accounted like streamed ones.
func (m *Middleware) Chat(ctx context.Context, model string, messages []core.Message) (string, error) {
	var acc core.Accumulator
	if err := m.ChatStream(ctx, model, messages, nil, acc.Add); err != nil {
		return "", err
	}
	reply, err := acc.Message()
	if err != nil {
		return "", err
	}
	return reply.Content, nil
}

// ChatStream forwards the request and records the tokens afterwards: the prompt
// is counted from the request, the completion from the fragments that arrived,
// unless the server reported exact usage. A failed attempt is accounted too,
// because its prompt still reached the server.
func (m *Middleware) ChatStream(ctx context.Context, model string, messages []core.Message, tools []core.ToolSpec, onEvent func(core.StreamEvent) error) error {
	return m.ChatStreamUsage(ctx, model, messages, tools, onEvent, nil)
}

// ChatStreamUsage is ChatStream with one addition: the tokens the request cost
// are also reported to onUsage — the very numbers recorded in the tracker,
// exact when the server reports them and an estimate otherwise. This makes
// *Middleware a usage reporter for the layer above, so exact counts survive a
// chain of wrappers. onUsage may be nil.
func (m *Middleware) ChatStreamUsage(ctx context.Context, model string, messages []core.Message, tools []core.ToolSpec, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error {
	if m.tracker == nil || m.provider == "" {
		return forwardUsage(ctx, m.inner, model, messages, tools, onEvent, onUsage)
	}
	prompt := core.MessagesTokens(messages)
	var reply strings.Builder
	var exact *openai.Usage
	report := func(err error) error {
		p, c := prompt, core.EstimateTokens(reply.String())
		if exact != nil {
			p, c = exact.PromptTokens, exact.CompletionTokens
		}
		m.tracker.Record(m.provider, model, p, c)
		if onUsage != nil {
			onUsage(openai.Usage{PromptTokens: p, CompletionTokens: c})
		}
		return err
	}
	if onEvent == nil {
		return report(m.inner.ChatStream(ctx, model, messages, tools, nil))
	}
	forward := func(ev core.StreamEvent) error {
		accumulate(&reply, ev)
		return onEvent(ev)
	}
	if reporter, ok := m.inner.(usageReporter); ok {
		return report(reporter.ChatStreamUsage(ctx, model, messages, tools, forward, func(u openai.Usage) { exact = &u }))
	}
	return report(m.inner.ChatStream(ctx, model, messages, tools, forward))
}

// forwardUsage serves a request through a provider that records nothing,
// reporting the tokens to onUsage when asked: exactly when the inner provider
// reports them, by estimate otherwise.
func forwardUsage(ctx context.Context, inner core.Provider, model string, messages []core.Message, tools []core.ToolSpec, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error {
	if onUsage == nil {
		return inner.ChatStream(ctx, model, messages, tools, onEvent)
	}
	if reporter, ok := inner.(usageReporter); ok {
		return reporter.ChatStreamUsage(ctx, model, messages, tools, onEvent, onUsage)
	}
	var reply strings.Builder
	forward := func(ev core.StreamEvent) error {
		accumulate(&reply, ev)
		if onEvent == nil {
			return nil
		}
		return onEvent(ev)
	}
	err := inner.ChatStream(ctx, model, messages, tools, forward)
	onUsage(openai.Usage{
		PromptTokens:     core.MessagesTokens(messages),
		CompletionTokens: core.EstimateTokens(reply.String()),
	})
	return err
}

// accumulate folds the fragments that carry tokens into the reply estimate.
func accumulate(dst *strings.Builder, ev core.StreamEvent) {
	switch ev.Kind {
	case core.EventText:
		dst.WriteString(ev.Text)
	case core.EventToolCall:
		dst.WriteString(ev.Arguments)
	}
}
