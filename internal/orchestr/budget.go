package orchestr

import (
	"context"
	"fmt"
	"strings"

	"agentum/internal/agentlog"
	"agentum/internal/core"
	"agentum/internal/mesh"
	"agentum/internal/policy"
	"agentum/internal/providers/openai"
)

// budgeted is the core.Provider of a slot: it enforces the token budget,
// records the tokens_used events, and routes the request through the registry
// with its fallback and accounting.
type budgeted struct{ slot *Slot }

// Models asks the provider behind the model reference of the slot. The data
// policy is checked first: listing models is an outgoing action too.
func (b *budgeted) Models(ctx context.Context) ([]string, error) {
	if err := b.slot.proj.checkSlot(b.slot); err != nil {
		return nil, err
	}
	p, _, err := b.slot.proj.provider.Resolve(b.slot.currentModel())
	if err != nil {
		return nil, err
	}
	return p.Models(ctx)
}

// Chat requests a whole reply through ChatStream, so buffered requests are
// accounted like streamed ones.
func (b *budgeted) Chat(ctx context.Context, model string, messages []core.Message) (string, error) {
	var acc core.Accumulator
	if err := b.ChatStream(ctx, model, messages, nil, acc.Add); err != nil {
		return "", err
	}
	reply, err := acc.Message()
	if err != nil {
		return "", err
	}
	return reply.Content, nil
}

// ChatStream serves one request of the slot: the budget is checked first, the
// request goes through the registry, and the tokens are accounted afterwards
// with a tokens_used event. The model argument is the reference of the slot;
// a slot has exactly one model, so it is routed by the slot itself.
func (b *budgeted) ChatStream(ctx context.Context, _ string, messages []core.Message, tools []core.ToolSpec, onEvent func(core.StreamEvent) error) error {
	s := b.slot
	// The data policy is checked before every request: a provider the project
	// forbids never sees the prompt. The same check rides on the context as
	// the gate for the fallback, so switching to a forbidden model is refused
	// too, with a policy_denied event naming the slot.
	target, child := s.requestTarget()
	messages = s.routingMessages(messages)
	tools = s.toolsFor(target, tools)
	if err := s.proj.checkTarget(s.role, target, child); err != nil {
		return err
	}
	ctx = policy.WithFallbackCheck(ctx, func(info policy.ProviderInfo) error {
		if err := s.proj.checkPolicy(s.role, info); err != nil {
			return err
		}
		if child != nil || s.proj.rules().Enabled {
			return fmt.Errorf("резервного исполнителя выбирает Прораб")
		}
		return nil
	})
	// The reasoning effort of the role rides the request context: the
	// provider clients fold it into their wire format.
	ctx = core.WithReasoning(ctx, s.Reasoning())
	if err := s.checkBudget(); err != nil {
		return err
	}
	messages, err := s.prepareContext(target, messages, tools)
	if err != nil {
		return err
	}
	if onEvent == nil {
		onEvent = func(core.StreamEvent) error { return nil }
	}
	prompt := core.MessagesTokens(messages)
	var reply strings.Builder
	buf := new(core.ThinkingBuffer)
	ctx = core.WithThinkingBuffer(ctx, buf)
	s.mu.Lock()
	s.thinking = buf
	initial := s.counters.ContextUsed
	track := s.limits != nil
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.thinking == buf {
			s.thinkingIgnored = buf.Snapshot().Ignored
			s.thinking = nil
		}
	}()
	var exact *openai.Usage
	ctx, stop := core.WatchStream(ctx, s.Limits(), nil)
	defer stop()
	forward := func(ev core.StreamEvent) error {
		core.StreamFragment(ctx, ev)
		if strings.HasPrefix(target, mesh.Prefix) && ev.Kind == core.EventToolCall && ev.Name != "" {
			allowed := false
			for _, spec := range tools {
				if spec.Function.Name == ev.Name {
					allowed = true
					break
				}
			}
			if !allowed {
				return fmt.Errorf("сетевая модель запросила недоступный инструмент %q", ev.Name)
			}
		}
		accumulate(&reply, ev)
		if track {
			s.mu.Lock()
			s.counters.ContextUsed = initial + core.EstimateTokens(reply.String())
			s.mu.Unlock()
		}
		return onEvent(ev)
	}
	err = s.proj.provider.ChatStreamUsage(ctx, target, messages, tools, forward, func(u openai.Usage) { exact = &u })
	if ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	used, completion := prompt, core.EstimateTokens(reply.String())
	if exact != nil {
		used, completion = exact.PromptTokens, exact.CompletionTokens
	}
	s.mu.Lock()
	if s.limits != nil {
		s.counters.ContextUsed = initial + completion
		if used > 0 && exact != nil {
			s.counters.ContextUsed = used + completion
		}
	}
	s.mu.Unlock()
	spent := s.addTokens(used + completion)
	s.journal.Record(s.role, agentlog.KindTokensUsed, map[string]string{
		"model":      target,
		"prompt":     fmt.Sprint(used),
		"completion": fmt.Sprint(completion),
		"spent":      fmt.Sprint(spent),
		"budget":     fmt.Sprint(s.Budget()),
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

// clip bounds text to n runes and marks the cut with an ellipsis.
func clip(text string, n int) string {
	if len(text) <= n {
		return text
	}
	runes := []rune(text)
	if len(runes) > n {
		runes = runes[:n]
	}
	return string(runes) + "…"
}
