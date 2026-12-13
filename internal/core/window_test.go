package core

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestEstimateTokens(t *testing.T) {
	for text, want := range map[string]int{"": 0, "a": 1, "abcd": 1, "abcde": 2, "привет": 3} {
		if got := EstimateTokens(text); got != want {
			t.Errorf("EstimateTokens(%q) = %d, want %d", text, got, want)
		}
	}
}

func TestMessagesTokens(t *testing.T) {
	if got, want := MessagesTokens([]Message{{Role: "user", Content: "abcd"}}), EstimateTokens("user")+1; got != want {
		t.Errorf("MessagesTokens = %d, want %d", got, want)
	}
	call := []Message{{
		Role:      "assistant",
		ToolCalls: []ToolCall{{ID: "call_1", Name: "echo", Arguments: json.RawMessage(`{"text":"abcd"}`)}},
	}}
	want := EstimateTokens("assistant") + EstimateTokens("call_1") + EstimateTokens("echo") + EstimateTokens(`{"text":"abcd"}`)
	if got := MessagesTokens(call); got != want {
		t.Errorf("MessagesTokens = %d, want %d", got, want)
	}
	if got := MessagesTokens(nil); got != 0 {
		t.Errorf("MessagesTokens(nil) = %d", got)
	}
}

// turn returns a user/assistant pair whose content occupies size tokens.
func turn(size int) []Message {
	text := strings.Repeat("x", size*bytesPerToken)
	return []Message{{Role: "user", Content: text}, {Role: "assistant", Content: "ответ"}}
}

func TestFitWindow(t *testing.T) {
	if got := FitWindow(nil, 10); got != nil {
		t.Errorf("FitWindow(nil) = %v", got)
	}
	history := append(turn(40), turn(40)...)
	full := MessagesTokens(history)
	if got := FitWindow(history, 0); !reflect.DeepEqual(got, history) {
		t.Error("a non-positive budget must keep everything")
	}
	if got := FitWindow(history, full+1); !reflect.DeepEqual(got, history) {
		t.Error("a large budget must keep everything")
	}
	// The oldest turn is dropped as a pair; the newest turn survives.
	want := history[2:]
	if got := FitWindow(history, MessagesTokens(want)); !reflect.DeepEqual(got, want) {
		t.Errorf("FitWindow = %+v, want %+v", got, want)
	}
	// The result never aliases the caller's slice.
	got := FitWindow(history, MessagesTokens(want))
	got[0] = Message{Role: "user", Content: "подмена"}
	if history[2].Content != strings.Repeat("x", 40*bytesPerToken) {
		t.Error("FitWindow returned the caller's slice")
	}
}

func TestFitWindowKeepsSystemAndTurnsIntact(t *testing.T) {
	system := Message{Role: "system", Content: "инструкция"}
	big := strings.Repeat("x", 40*bytesPerToken)
	// The first turn ends with a tool result that must not outlive the assistant
	// message that requested it.
	first := []Message{
		{Role: "user", Content: big},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c1", Name: "echo", Arguments: json.RawMessage(`{}`)}}},
		{Role: "tool", ToolCallID: "c1", Content: big},
	}
	fresh := []Message{{Role: "user", Content: "новый"}, {Role: "assistant", Content: "готово"}}
	messages := append([]Message{system}, first...)
	messages = append(messages, fresh...)
	budget := MessagesTokens(append([]Message{system}, fresh...))
	want := append([]Message{system}, fresh...)
	if got := FitWindow(messages, budget); !reflect.DeepEqual(got, want) {
		t.Errorf("FitWindow = %+v, want %+v", got, want)
	}
	// A newest turn larger than the budget is kept intact rather than emptied.
	huge := []Message{system, {Role: "user", Content: strings.Repeat("x", 500*bytesPerToken)}}
	if got := FitWindow(huge, 10); len(got) != len(huge) {
		t.Errorf("oversized newest turn was dropped: %d of %d messages", len(got), len(huge))
	}
	// Without a user message there is no turn boundary to drop.
	only := []Message{system, {Role: "assistant", Content: strings.Repeat("z", 100*bytesPerToken)}}
	if got := FitWindow(only, 1); len(got) != len(only) {
		t.Errorf("FitWindow = %+v, want everything", got)
	}
}
