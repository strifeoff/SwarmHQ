package chatgpt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agentum/internal/chatgptauth"
	"agentum/internal/core"
	"agentum/internal/providers/openai"
)

// newTestStore builds a token store with a valid sign-in, so the client
// never reaches the network for a refresh.
func newTestStore(t *testing.T) *chatgptauth.Store {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	s, err := chatgptauth.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Set(chatgptauth.Tokens{
		AccessToken: "test-access",
		AccountID:   "acct-1",
		ExpiresAt:   time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestChatStreamTextAndUsage(t *testing.T) {
	var auth, account, originator string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" {
			http.Error(w, "path", http.StatusNotFound)
			return
		}
		auth = r.Header.Get("Authorization")
		account = r.Header.Get("chatgpt-account-id")
		originator = r.Header.Get("originator")
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: response.created\ndata: {\"type\":\"response.created\"}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"привет\"}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\", мир\"}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":11,\"output_tokens\":3}}}\n\n")
	}))
	defer srv.Close()
	client, err := New(Config{Auth: newTestStore(t), BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	var events []core.StreamEvent
	var usage openai.Usage
	err = client.ChatStreamUsage(context.Background(), "gpt-5.1", []core.Message{{Role: "user", Content: "привет"}}, nil,
		func(ev core.StreamEvent) error { events = append(events, ev); return nil },
		func(u openai.Usage) { usage = u })
	if err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer test-access" || account != "acct-1" || originator != DefaultOriginator {
		t.Errorf("headers: auth=%q account=%q originator=%q", auth, account, originator)
	}
	if len(events) != 3 || events[0].Text != "привет" || events[1].Text != ", мир" || events[2].Kind != core.EventDone {
		t.Errorf("events = %+v", events)
	}
	if usage.PromptTokens != 11 || usage.CompletionTokens != 3 {
		t.Errorf("usage = %+v", usage)
	}
}

func TestChatStreamToolCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.output_item.added\",\"item\":{\"type\":\"function_call\",\"id\":\"fc1\",\"call_id\":\"call_1\",\"name\":\"echo\"}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.function_call_arguments.delta\",\"item_id\":\"fc1\",\"delta\":\"{\\\"ms\"}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.function_call_arguments.delta\",\"item_id\":\"fc1\",\"delta\":\"g\\\":\\\"раз\\\"}\"}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":5,\"output_tokens\":2}}}\n\n")
	}))
	defer srv.Close()
	client, err := New(Config{Auth: newTestStore(t), BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	var acc core.Accumulator
	if err := client.ChatStream(context.Background(), "gpt-5.1", []core.Message{{Role: "user", Content: "зови инструмент"}}, nil, acc.Add); err != nil {
		t.Fatal(err)
	}
	reply, err := acc.Message()
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.ToolCalls) != 1 || reply.ToolCalls[0].Name != "echo" || reply.ToolCalls[0].ID != "call_1" {
		t.Fatalf("tool calls = %+v", reply.ToolCalls)
	}
	if string(reply.ToolCalls[0].Arguments) != `{"msg":"раз"}` {
		t.Errorf("arguments = %s", reply.ToolCalls[0].Arguments)
	}
}

func TestChatStreamFailed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"message\":\"лимит подписки исчерпан\"}}}\n\n")
	}))
	defer srv.Close()
	client, err := New(Config{Auth: newTestStore(t), BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	err = client.ChatStream(context.Background(), "gpt-5.1", []core.Message{{Role: "user", Content: "привет"}}, nil,
		func(core.StreamEvent) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "лимит подписки исчерпан") {
		t.Errorf("err = %v", err)
	}
}

func TestChatStreamNotLoggedIn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	store, err := chatgptauth.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	client, err := New(Config{Auth: store, BaseURL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	err = client.ChatStream(context.Background(), "gpt-5.1", []core.Message{{Role: "user", Content: "привет"}}, nil,
		func(core.StreamEvent) error { return nil })
	if !errors.Is(err, chatgptauth.ErrNotLoggedIn) {
		t.Errorf("err = %v, want ErrNotLoggedIn", err)
	}
}

func TestBuildRequestConversion(t *testing.T) {
	messages := []core.Message{
		{Role: "system", Content: "ты — помощник"},
		{Role: "user", Content: "привет", Images: []string{"data:image/png;base64,AAA"}},
		{Role: "assistant", Content: "минутку", ToolCalls: []core.ToolCall{{ID: "c1", Name: "echo", Arguments: json.RawMessage(`{"msg":"раз"}`)}}},
		{Role: "tool", ToolCallID: "c1", Content: "раз"},
	}
	req := buildRequest("gpt-5.1", messages, []core.ToolSpec{{Type: "function", Function: core.FunctionSpec{Name: "echo", Description: "эхо", Parameters: map[string]any{"type": "object"}}}}, true)
	if req.Instructions != "ты — помощник" {
		t.Errorf("instructions = %q", req.Instructions)
	}
	if req.Model != "gpt-5.1" || !req.Stream || req.Store {
		t.Errorf("request = %+v", req)
	}
	if len(req.Input) != 4 {
		t.Fatalf("input = %+v", req.Input)
	}
	parts := req.Input[0]["content"].([]map[string]any)
	if parts[0]["type"] != "input_text" || parts[1]["type"] != "input_image" {
		t.Errorf("user parts = %+v", parts)
	}
	assistant := req.Input[1]
	if assistant["type"] != "message" || assistant["role"] != "assistant" {
		t.Errorf("assistant = %+v", assistant)
	}
	call := req.Input[2]
	if call["type"] != "function_call" || call["call_id"] != "c1" || call["name"] != "echo" || call["arguments"] != `{"msg":"раз"}` {
		t.Errorf("call = %+v", call)
	}
	toolOut := req.Input[3]
	if toolOut["type"] != "function_call_output" || toolOut["call_id"] != "c1" || toolOut["output"] != "раз" {
		t.Errorf("tool output = %+v", toolOut)
	}
	if len(req.Tools) != 1 || req.Tools[0]["name"] != "echo" || req.Tools[0]["strict"] != false {
		t.Errorf("tools = %+v", req.Tools)
	}
}

func TestCompleteOnceBuffered(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"output":[{"type":"message","content":[{"type":"output_text","text":"целый ответ"}]},{"type":"function_call","call_id":"c9","name":"echo","arguments":"{}"}],"usage":{"input_tokens":4,"output_tokens":2}}`)
	}))
	defer srv.Close()
	client, err := New(Config{Auth: newTestStore(t), BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	var acc core.Accumulator
	var usage openai.Usage
	if err := client.ChatStreamUsage(context.Background(), "gpt-5.1", []core.Message{{Role: "user", Content: "привет"}}, nil, acc.Add, func(u openai.Usage) { usage = u }); err != nil {
		t.Fatal(err)
	}
	reply, err := acc.Message()
	if err != nil {
		t.Fatal(err)
	}
	if reply.Content != "целый ответ" || len(reply.ToolCalls) != 1 {
		t.Errorf("reply = %+v", reply)
	}
	if usage.PromptTokens != 4 || usage.CompletionTokens != 2 {
		t.Errorf("usage = %+v", usage)
	}
}

func TestNewRejectsBadBase(t *testing.T) {
	if _, err := New(Config{Auth: newTestStore(t), BaseURL: "ftp://example.com"}); err == nil {
		t.Error("accepted an ftp base")
	}
	if _, err := New(Config{}); err == nil {
		t.Error("accepted a nil auth store")
	}
}

// TestChatStreamNoContentType pins the live quirk of the subscription
// backend: it answers /responses with a Server-Sent Event stream while omitting
// the Content-Type header, so the form of the answer is decided by its first
// byte, not by the header.
func TestChatStreamNoContentType(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// text/plain stands in for a missing header: Go sniffs a Content-Type
		// in, and the old header-based dispatch failed on it.
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "event: response.created\ndata: {\"type\":\"response.created\"}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"привет\"}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":4,\"output_tokens\":2}}}\n\n")
	}))
	defer srv.Close()
	client, err := New(Config{Auth: newTestStore(t), BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	var events []core.StreamEvent
	err = client.ChatStreamUsage(context.Background(), "gpt-5.6-sol", []core.Message{{Role: "user", Content: "привет"}}, nil,
		func(ev core.StreamEvent) error { events = append(events, ev); return nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Text != "привет" || events[1].Kind != core.EventDone {
		t.Errorf("events = %+v", events)
	}
}

// TestErrorText pins the readable sentence of a failure body: the backend
// rejects unknown models with {"detail":..., "error":{"message":...}}.
func TestErrorText(t *testing.T) {
	got := errorText([]byte(`{"detail":"The 'gpt-5.1-codex' model is not supported.","error":{"type":"invalid_request_error","code":"model_not_found","message":"The 'gpt-5.1-codex' model is not supported."}}`))
	if got != "The 'gpt-5.1-codex' model is not supported." {
		t.Errorf("errorText = %q", got)
	}
	got = errorText([]byte("plain text failure\nsecond line"))
	if got != "plain text failure" {
		t.Errorf("errorText fallback = %q", got)
	}
}

func TestModelsSlugCatalog(t *testing.T) {
	// The subscription backend may answer in the Codex catalog shape: a
	// "models" list of slugs instead of the OpenAI "data" list.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			http.Error(w, "path", http.StatusNotFound)
			return
		}
		fmt.Fprint(w, `{"models":[{"slug":"gpt-5.1-codex"},{"slug":"gpt-5.1"}]}`)
	}))
	defer srv.Close()
	client, err := New(Config{Auth: newTestStore(t), BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	ids, err := client.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] != "gpt-5.1-codex" || ids[1] != "gpt-5.1" {
		t.Errorf("ids = %v", ids)
	}
}

// TestReasoningEffortRidesTheRequest checks that the effort of the context
// becomes the reasoning object of the Responses API body, and that a request
// without one carries no reasoning at all.
func TestReasoningEffortRidesTheRequest(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ок\"}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
	}))
	defer srv.Close()
	client, err := New(Config{Auth: newTestStore(t), BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	ctx := core.WithReasoning(context.Background(), "medium")
	if err := client.ChatStream(ctx, "gpt-5.1", []core.Message{{Role: "user", Content: "привет"}}, nil,
		func(core.StreamEvent) error { return nil }); err != nil {
		t.Fatal(err)
	}
	reasoning, ok := got["reasoning"].(map[string]any)
	if !ok || reasoning["effort"] != "medium" {
		t.Errorf("reasoning = %v, want {effort: medium}", got["reasoning"])
	}
	got = nil
	if err := client.ChatStream(context.Background(), "gpt-5.1", []core.Message{{Role: "user", Content: "привет"}}, nil,
		func(core.StreamEvent) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, ok := got["reasoning"]; ok {
		t.Errorf("the plain request carries reasoning: %v", got["reasoning"])
	}
}

func TestModelsSortNewestFirst(t *testing.T) {
	ids := []string{"gpt-5.6-luna", "codex-auto-review", "gpt-6.2-sol", "gpt-reserve", "gpt-6.10-astra", "gpt-6.2-astra", "gpt-6-astra"}
	sortModels(ids)
	want := []string{"gpt-6.10-astra", "gpt-6.2-sol", "gpt-6.2-astra", "gpt-6-astra", "gpt-5.6-luna", "codex-auto-review", "gpt-reserve"}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("sorted = %v, want %v", ids, want)
		}
	}
}
