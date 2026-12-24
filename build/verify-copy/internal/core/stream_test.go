package core

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestStreamKindString(t *testing.T) {
	for kind, want := range map[StreamKind]string{EventText: "text", EventToolCall: "tool_call", EventDone: "done", EventToolResult: "tool_result", StreamKind(9): "unknown"} {
		if got := kind.String(); got != want {
			t.Errorf("StreamKind(%d).String() = %q, want %q", kind, got, want)
		}
	}
}

func TestAccumulatorIgnoresToolResult(t *testing.T) {
	var acc Accumulator
	if err := acc.Add(StreamEvent{Kind: EventText, Text: "текст"}); err != nil {
		t.Fatal(err)
	}
	// Tool results are produced by the session, not by a server: folding them
	// changes nothing.
	if err := acc.Add(StreamEvent{Kind: EventToolResult, Name: "echo", Output: "результат"}); err != nil {
		t.Fatalf("accumulator rejected a tool result: %v", err)
	}
	if err := acc.Add(StreamEvent{Kind: EventDone, FinishReason: "stop"}); err != nil {
		t.Fatal(err)
	}
	reply, err := acc.Message()
	if err != nil || reply.Content != "текст" || len(reply.ToolCalls) != 0 {
		t.Errorf("Message() = %+v, %v", reply, err)
	}
}

func TestAccumulatorText(t *testing.T) {
	var acc Accumulator
	for _, text := range []string{"привет", ", ", "мир"} {
		if err := acc.Add(StreamEvent{Kind: EventText, Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	if err := acc.Add(StreamEvent{Kind: EventDone, FinishReason: "stop"}); err != nil {
		t.Fatal(err)
	}
	reply, err := acc.Message()
	if err != nil {
		t.Fatal(err)
	}
	want := Message{Role: "assistant", Content: "привет, мир"}
	if !reflect.DeepEqual(reply, want) {
		t.Errorf("Message() = %+v, want %+v", reply, want)
	}
}

func TestAccumulatorSplitToolCalls(t *testing.T) {
	var acc Accumulator
	events := []StreamEvent{
		{Kind: EventText, Text: "сейчас проверю"},
		{Kind: EventToolCall, Index: 1, ID: "call_b", Name: "upper"},
		{Kind: EventToolCall, Index: 0, ID: "call_a", Name: "echo", Arguments: `{"text":"`},
		{Kind: EventToolCall, Index: 1, Arguments: `{"text":"`},
		{Kind: EventToolCall, Index: 0, Arguments: `привет"}`},
		{Kind: EventToolCall, Index: 1, Name: "upper", Arguments: `привет"}`},
		{Kind: EventToolCall, Index: 0, ID: "call_a", Name: "echo"},
		{Kind: EventDone, FinishReason: "tool_calls"},
	}
	for _, ev := range events {
		if err := acc.Add(ev); err != nil {
			t.Fatal(err)
		}
	}
	reply, err := acc.Message()
	if err != nil {
		t.Fatal(err)
	}
	if reply.Content != "сейчас проверю" {
		t.Errorf("content = %q", reply.Content)
	}
	want := []ToolCall{
		{ID: "call_a", Name: "echo", Arguments: json.RawMessage(`{"text":"привет"}`)},
		{ID: "call_b", Name: "upper", Arguments: json.RawMessage(`{"text":"привет"}`)},
	}
	if !reflect.DeepEqual(reply.ToolCalls, want) {
		t.Errorf("ToolCalls = %+v, want %+v", reply.ToolCalls, want)
	}
}

func TestAccumulatorDefaultsAndErrors(t *testing.T) {
	var acc Accumulator
	if _, err := acc.Message(); !errors.Is(err, ErrEmpty) {
		t.Errorf("empty accumulator error = %v, want %v", err, ErrEmpty)
	}
	// Arguments the server never sent become an empty object, and a call without
	// an ID gets a placeholder.
	for _, ev := range []StreamEvent{{Kind: EventToolCall, Index: 0, Name: "echo"}} {
		if err := acc.Add(ev); err != nil {
			t.Fatal(err)
		}
	}
	reply, err := acc.Message()
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.ToolCalls) != 1 || string(reply.ToolCalls[0].Arguments) != "{}" || !strings.HasPrefix(reply.ToolCalls[0].ID, "call_0_") {
		t.Errorf("ToolCalls = %+v", reply.ToolCalls)
	}

	var partial Accumulator
	if err := partial.Add(StreamEvent{Kind: EventToolCall, Index: 0, Name: "echo", Arguments: `{"te`}); err != nil {
		t.Fatal(err)
	}
	if _, err := partial.Message(); err == nil || !strings.Contains(err.Error(), "not valid JSON") {
		t.Errorf("truncated arguments error = %v", err)
	}

	for _, ev := range []StreamEvent{
		{Kind: EventToolCall, Index: -1, Name: "echo"},
		{Kind: StreamKind(42)},
	} {
		var broken Accumulator
		if err := broken.Add(ev); err == nil {
			t.Errorf("accepted event %+v", ev)
		}
	}
	var conflict Accumulator
	if err := conflict.Add(StreamEvent{Kind: EventToolCall, Index: 0, ID: "a", Name: "echo"}); err != nil {
		t.Fatal(err)
	}
	if err := conflict.Add(StreamEvent{Kind: EventToolCall, Index: 0, ID: "b"}); err == nil {
		t.Error("accepted a changed ID")
	}
	if err := conflict.Add(StreamEvent{Kind: EventToolCall, Index: 0, Name: "other"}); err == nil {
		t.Error("accepted a changed name")
	}
}

// TestFallbackToolCallIDsUniqueAcrossReplies pins the fix for the 400 that
// strict OpenAI-compatible servers answer when the history carries duplicate
// tool_call_ids: a server that sends no IDs of its own must still produce
// unique fallback IDs in every reply of one session.
func TestFallbackToolCallIDsUniqueAcrossReplies(t *testing.T) {
	seen := map[string]bool{}
	for reply := 0; reply < 3; reply++ {
		var a Accumulator
		for i := 0; i < 2; i++ {
			if err := a.Add(StreamEvent{Kind: EventToolCall, Index: i, Name: "run_command", Arguments: "{}"}); err != nil {
				t.Fatal(err)
			}
		}
		msg, err := a.Message()
		if err != nil {
			t.Fatal(err)
		}
		if len(msg.ToolCalls) != 2 {
			t.Fatalf("calls = %d", len(msg.ToolCalls))
		}
		for _, call := range msg.ToolCalls {
			if call.ID == "" {
				t.Fatal("a call without an ID stayed without one")
			}
			if seen[call.ID] {
				t.Fatalf("duplicate fallback ID %q across replies", call.ID)
			}
			seen[call.ID] = true
		}
	}
}
