package anthropic

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentum/internal/core"
	"agentum/internal/providers/openai"
)

func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	client, err := New(Config{
		Endpoint:   srv.URL,
		APIKeyFunc: func() string { return "test-key" },
	})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestChatStreamTextAndUsage(t *testing.T) {
	var apiKey, version string
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			http.Error(w, "path", http.StatusNotFound)
			return
		}
		apiKey = r.Header.Get("x-api-key")
		version = r.Header.Get("anthropic-version")
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":7}}}\n\n")
		fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"привет\"}}\n\n")
		fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\", мир\"}}\n\n")
		fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":3}}\n\n")
		fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	})
	var events []core.StreamEvent
	var usage openai.Usage
	err := client.ChatStreamUsage(context.Background(), "claude-sonnet-4-5", []core.Message{{Role: "user", Content: "привет"}}, nil,
		func(ev core.StreamEvent) error { events = append(events, ev); return nil },
		func(u openai.Usage) { usage = u })
	if err != nil {
		t.Fatal(err)
	}
	if apiKey != "test-key" || version != apiVersion {
		t.Errorf("headers: key=%q version=%q", apiKey, version)
	}
	if len(events) != 3 || events[0].Text != "привет" || events[1].Text != ", мир" || events[2].Kind != core.EventDone {
		t.Errorf("events = %+v", events)
	}
	if usage.PromptTokens != 7 || usage.CompletionTokens != 3 {
		t.Errorf("usage = %+v", usage)
	}
}

func TestChatStreamToolUse(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":5}}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"call_1\",\"name\":\"get_weather\"}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"city\\\":\"}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"\\\"Москва\\\"}\"}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":9}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"message_stop\"}\n\n")
	})
	var events []core.StreamEvent
	err := client.ChatStreamUsage(context.Background(), "claude-sonnet-4-5", []core.Message{{Role: "user", Content: "погода?"}}, nil,
		func(ev core.StreamEvent) error { events = append(events, ev); return nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 4 || events[0].Kind != core.EventToolCall || events[0].ID != "call_1" || events[0].Name != "get_weather" {
		t.Fatalf("events = %+v", events)
	}
	args := string(events[1].Arguments) + string(events[2].Arguments)
	if !strings.Contains(args, "city") || !strings.Contains(args, "Москва") {
		t.Errorf("args = %q", args)
	}
	if events[3].Kind != core.EventDone {
		t.Errorf("last event = %+v", events[3])
	}
}

func TestBufferedJSONAnswer(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"content":[{"type":"text","text":"привет"},{"type":"tool_use","id":"call_2","name":"f","input":{"a":1}}],"usage":{"input_tokens":4,"output_tokens":6}}`)
	})
	var events []core.StreamEvent
	var usage openai.Usage
	err := client.ChatStreamUsage(context.Background(), "claude-sonnet-4-5", nil, nil,
		func(ev core.StreamEvent) error { events = append(events, ev); return nil },
		func(u openai.Usage) { usage = u })
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 || events[0].Text != "привет" || events[1].Kind != core.EventToolCall || events[2].Kind != core.EventDone {
		t.Fatalf("events = %+v", events)
	}
	if usage.PromptTokens != 4 || usage.CompletionTokens != 6 {
		t.Errorf("usage = %+v", usage)
	}
}

func TestModelsAndErrorText(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"type":"model","id":"claude-sonnet-4-5"},{"type":"model","id":"claude-opus-4-1"}]}`)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"type":"error","error":{"type":"invalid_request_error","message":"model not found"}}`)
	})
	ids, err := client.Models(context.Background())
	if err != nil || len(ids) != 2 || ids[0] != "claude-sonnet-4-5" {
		t.Errorf("models = %v, err = %v", ids, err)
	}
	err = client.ChatStreamUsage(context.Background(), "nope", nil, nil, func(core.StreamEvent) error { return nil }, nil)
	if err == nil || !strings.Contains(err.Error(), "model not found") {
		t.Errorf("error = %v", err)
	}
	if got := errorText([]byte(`{"type":"error","error":{"message":"сломалось"}}`)); got != "сломалось" {
		t.Errorf("errorText = %q", got)
	}
	if got := errorText([]byte("plain\nline")); got != "plain" {
		t.Errorf("errorText fallback = %q", got)
	}
}

func TestBuildRequestFolding(t *testing.T) {
	messages := []core.Message{
		{Role: "system", Content: "инструкция"},
		{Role: "user", Content: "привет", Images: []string{"data:image/png;base64,AAAA"}},
		{Role: "assistant", Content: "мысль", ToolCalls: []core.ToolCall{{ID: "call_1", Name: "f", Arguments: json.RawMessage(`{"a":1}`)}}},
		{Role: "tool", ToolCallID: "call_1", Content: "результат"},
		{Role: "tool", ToolCallID: "call_2", Content: "результат2"},
	}
	req := buildRequest("claude-sonnet-4-5", messages, nil, true, "")
	if req.System != "инструкция" || req.MaxTokens != defaultMaxTokens || !req.Stream {
		t.Errorf("head = %+v", req)
	}
	if len(req.Messages) != 3 {
		t.Fatalf("messages = %+v", req.Messages)
	}
	// The two tool results merge into the single user message after the
	// assistant: the API demands the roles to alternate.
	last := req.Messages[2]
	if last["role"] != "user" {
		t.Errorf("last role = %v", last["role"])
	}
	blocks := last["content"].([]map[string]any)
	if len(blocks) != 2 || blocks[0]["type"] != "tool_result" || blocks[0]["tool_use_id"] != "call_1" {
		t.Errorf("blocks = %+v", blocks)
	}
	userBlocks := req.Messages[0]["content"].([]map[string]any)
	if len(userBlocks) != 2 || userBlocks[1]["type"] != "image" {
		t.Errorf("user blocks = %+v", userBlocks)
	}
	assistantBlocks := req.Messages[1]["content"].([]map[string]any)
	if len(assistantBlocks) != 2 || assistantBlocks[1]["type"] != "tool_use" || assistantBlocks[1]["id"] != "call_1" {
		t.Errorf("assistant blocks = %+v", assistantBlocks)
	}
}

func TestNewRejectsBadBase(t *testing.T) {
	if _, err := New(Config{Endpoint: "ftp://example.com", APIKeyFunc: func() string { return "k" }}); err == nil {
		t.Error("accepted an ftp base")
	}
}

func TestBuildRequestThinking(t *testing.T) {
	// The reasoning effort becomes the extended-thinking block with a budget;
	// the empty effort leaves the block absent.
	messages := []core.Message{{Role: "user", Content: "hi"}}
	for effort, budget := range map[string]int{"minimal": 1024, "low": 2048, "medium": 8192, "high": 16384} {
		req := buildRequest("claude-sonnet-4-5", messages, nil, true, effort)
		if req.Thinking == nil || req.Thinking.Type != "enabled" || req.Thinking.BudgetTokens != budget {
			t.Errorf("effort %q: thinking = %+v", effort, req.Thinking)
		}
	}
	req := buildRequest("claude-sonnet-4-5", messages, nil, true, "")
	if req.Thinking != nil {
		t.Errorf("empty effort: thinking = %+v", req.Thinking)
	}
}
