package core

import (
	"context"
	"errors"
)

var ErrThinkingRejected = errors.New("локальный сервер отклонил параметр рассуждений. Выберите «Авто» в меню роли")

// The reasoning effort rides the request context: a slot attaches the effort
// of its role before a request, and the provider clients read it and fold it
// into their wire format (reasoning_effort for the chat completions, the
// reasoning object for the Responses API). The Provider interface stays as it
// is, and a request without the effort simply carries none.

type reasoningKey struct{}

// Effort levels a role may ask for, in the order the interface offers them.
// The empty one means the model decides on its own.
var reasoningEfforts = []string{"", "none", "minimal", "low", "medium", "high"}

// ValidReasoning reports whether the effort is one the interface offers; the
// empty one (the model decides) is valid too.
func ValidReasoning(effort string) bool {
	for _, e := range reasoningEfforts {
		if e == effort {
			return true
		}
	}
	return false
}

// WithReasoning attaches the reasoning effort of one request to the context.
// An empty effort attaches nothing, so the readers see no value.
func WithReasoning(ctx context.Context, effort string) context.Context {
	if effort == "" {
		return ctx
	}
	return context.WithValue(ctx, reasoningKey{}, effort)
}

// Reasoning reports the reasoning effort the context carries, empty when a
// request runs without one.
func Reasoning(ctx context.Context) string {
	if effort, ok := ctx.Value(reasoningKey{}).(string); ok {
		if effort == "none" && ctx.Value(localReasoningKey{}) != true {
			return ""
		}
		return effort
	}
	return ""
}
