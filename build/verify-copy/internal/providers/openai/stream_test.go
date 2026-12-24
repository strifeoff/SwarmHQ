package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"agentum/internal/core"
)

// echoSpec is the tool description sent with the requests of these tests.
var echoSpec = core.ToolSpec{
	Type:     "function",
	Function: core.FunctionSpec{Name: "echo", Description: "повторить текст", Parameters: map[string]any{"type": "object"}},
}

func TestChatStream(t *testing.T) {
	var (
		mu   sync.Mutex
		sent struct {
			Model    string          `json:"model"`
			Messages []core.Message  `json:"messages"`
			Tools    []core.ToolSpec `json:"tools"`
			Stream   bool            `json:"stream"`
		}
	)
	messages := []core.Message{{Role: "user", Content: "привет"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		err := json.NewDecoder(r.Body).Decode(&sent)
		mu.Unlock()
		if err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		flush := w.(http.Flusher).Flush
		// A comment line, an event field, and multi-line data must all be
		// tolerated; tool arguments arrive split across chunks.
		for _, line := range []string{
			`: heartbeat`,
			``,
			`data: {"choices":[{"delta":{"content":"привет"}}]}`,
			``,
			`data: {"choices":[{"delta":{"content":", "}}]}`,
			``,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function",`,
			`data:  "function":{"name":"echo","arguments":"{\"text\":\"м"}}]}}]}`,
			``,
			`event: message`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"ир\"}"}}]}}]}`,
			``,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_2","function":{"name":"echo"}}]}}]}`,
			``,
			`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			``,
			`data: [DONE]`,
			``,
		} {
			fmt.Fprintln(w, line)
			flush()
		}
	}))
	defer srv.Close()

	c, err := New(Config{Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	var events []core.StreamEvent
	err = c.ChatStream(context.Background(), "demo", messages, []core.ToolSpec{echoSpec}, func(ev core.StreamEvent) error {
		events = append(events, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	want := []core.StreamEvent{
		{Kind: core.EventText, Text: "привет"},
		{Kind: core.EventText, Text: ", "},
		{Kind: core.EventToolCall, Index: 0, ID: "call_1", Name: "echo", Arguments: `{"text":"м`},
		{Kind: core.EventToolCall, Index: 0, Arguments: `ир"}`},
		{Kind: core.EventToolCall, Index: 1, ID: "call_2", Name: "echo"},
		{Kind: core.EventDone, FinishReason: "tool_calls"},
	}
	if !reflect.DeepEqual(events, want) {
		t.Errorf("events:\n got %+v\nwant %+v", events, want)
	}
	var acc core.Accumulator
	for _, ev := range events {
		if err := acc.Add(ev); err != nil {
			t.Fatal(err)
		}
	}
	reply, err := acc.Message()
	if err != nil {
		t.Fatal(err)
	}
	wantReply := core.Message{Role: "assistant", Content: "привет, ", ToolCalls: []core.ToolCall{
		{ID: "call_1", Name: "echo", Arguments: json.RawMessage(`{"text":"мир"}`)},
		{ID: "call_2", Name: "echo", Arguments: json.RawMessage(`{}`)},
	}}
	if !reflect.DeepEqual(reply, wantReply) {
		t.Errorf("reply:\n got %+v\nwant %+v", reply, wantReply)
	}
	mu.Lock()
	defer mu.Unlock()
	if sent.Model != "demo" || !sent.Stream || len(sent.Messages) != 1 || sent.Messages[0].Content != "привет" {
		t.Errorf("request = %+v", sent)
	}
	if len(sent.Tools) != 1 || sent.Tools[0].Function.Name != "echo" || sent.Tools[0].Type != "function" {
		t.Errorf("request tools = %+v", sent.Tools)
	}
}

func TestChatStreamIsIncremental(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flush := w.(http.Flusher).Flush
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"раз\"}}]}\n\n")
		flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\" два\"},\"finish_reason\":\"stop\"}]}\n\n")
		flush()
	}))
	defer srv.Close()

	c, err := New(Config{Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	seen := make(chan core.StreamEvent, 4)
	done := make(chan error, 1)
	go func() {
		done <- c.ChatStream(context.Background(), "demo", nil, nil, func(ev core.StreamEvent) error {
			seen <- ev
			return nil
		})
	}()
	var events []core.StreamEvent
	select {
	case ev := <-seen:
		events = append(events, ev)
		if ev.Kind != core.EventText || ev.Text != "раз" {
			t.Errorf("first event = %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no fragment arrived while the server was still streaming")
	}
	// The server waits for the client, so the client must not buffer the answer.
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ChatStream: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ChatStream did not finish")
	}
	for {
		select {
		case ev := <-seen:
			events = append(events, ev)
		default:
			var text strings.Builder
			for _, ev := range events {
				if ev.Kind == core.EventText {
					text.WriteString(ev.Text)
				}
			}
			if text.String() != "раз два" {
				t.Errorf("text = %q, events = %+v", text.String(), events)
			}
			return
		}
	}
}

func TestChatStreamBufferedBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Model  string          `json:"model"`
			Stream bool            `json:"stream"`
			Tools  []core.ToolSpec `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if !input.Stream || len(input.Tools) != 0 {
			t.Errorf("request = %+v, want stream without tools", input)
		}
		// A server that ignores "stream" answers with one JSON body.
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"целый ответ","tool_calls":[{"id":"c1","type":"function","function":{"name":"echo","arguments":{"text":"тихо"}}}]}}]}`)
	}))
	defer srv.Close()

	c, err := New(Config{Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	var events []core.StreamEvent
	if err := c.ChatStream(context.Background(), "demo", nil, nil, func(ev core.StreamEvent) error {
		events = append(events, ev)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	want := []core.StreamEvent{
		{Kind: core.EventText, Text: "целый ответ"},
		{Kind: core.EventToolCall, Index: 0, ID: "c1", Name: "echo", Arguments: `{"text":"тихо"}`},
	}
	if !reflect.DeepEqual(events, want) {
		t.Errorf("events = %+v, want %+v", events, want)
	}
	// The buffered Chat call is the same path with the fragments accumulated.
	text, err := c.Chat(context.Background(), "demo", []core.Message{{Role: "user", Content: "вопрос"}})
	if err != nil || text != "целый ответ" {
		t.Errorf("Chat() = %q, %v", text, err)
	}
}

func TestChatStreamErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stream := func() {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
		}
		switch r.URL.Path {
		case "/unauthorized/chat/completions":
			http.Error(w, "bad key", http.StatusUnauthorized)
		case "/badrequest/chat/completions":
			http.Error(w, "bad model", http.StatusBadRequest)
		case "/status/chat/completions":
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		case "/garbage/chat/completions":
			stream()
			fmt.Fprint(w, "data: не JSON\n\n")
		case "/empty/chat/completions":
			stream()
		case "/truncated/chat/completions":
			stream()
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"почти\"}}]}\n\n")
		case "/failed/chat/completions":
			stream()
			fmt.Fprint(w, "data: {\"error\":{\"message\":\"модель перегружена\"}}\n\n")
		case "/choices/chat/completions":
			fmt.Fprint(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	for _, test := range []struct {
		root string
		want string
	}{
		{"unauthorized", "401"},
		{"badrequest", "400"},
		{"status", "503"},
		{"garbage", "decode stream chunk"},
		{"empty", "empty stream"},
		{"truncated", "stream ended before completion"},
		{"failed", "модель перегружена"},
		{"choices", "missing chat completion content"},
	} {
		c, err := New(Config{Endpoint: srv.URL + "/" + test.root})
		if err != nil {
			t.Fatal(err)
		}
		err = c.ChatStream(context.Background(), "demo", nil, nil, func(core.StreamEvent) error { return nil })
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: ChatStream() error = %v, want it to mention %q", test.root, err, test.want)
		}
	}
	c, err := New(Config{Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ChatStream(context.Background(), "demo", nil, nil, nil); err == nil {
		t.Error("accepted a missing event callback")
	}
	// A cancelled context stops the request before anything is reported.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.ChatStream(ctx, "demo", nil, nil, func(core.StreamEvent) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("ChatStream() error = %v, want context.Canceled", err)
	}
}

func TestUsageFromStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		// The usage object arrives with the finish chunk and is repeated once;
		// the first report wins.
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ок\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":7}}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":7}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	c, err := New(Config{Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	var got []Usage
	if err := c.ChatStreamUsage(context.Background(), "demo", nil, nil, func(core.StreamEvent) error { return nil }, func(u Usage) {
		got = append(got, u)
	}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []Usage{{PromptTokens: 11, CompletionTokens: 7}}) {
		t.Errorf("usage reports = %+v", got)
	}
	// Without the extra callback the stream behaves exactly as before.
	if err := c.ChatStream(context.Background(), "demo", nil, nil, func(core.StreamEvent) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestUsageFromBufferedBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"привет"}}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`)
	}))
	defer srv.Close()

	c, err := New(Config{Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	var got []Usage
	if err := c.ChatStreamUsage(context.Background(), "demo", nil, nil, func(core.StreamEvent) error { return nil }, func(u Usage) {
		got = append(got, u)
	}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []Usage{{PromptTokens: 3, CompletionTokens: 2}}) {
		t.Errorf("usage reports = %+v", got)
	}
}

func TestChatStreamCancelAndBreak(t *testing.T) {
	t.Run("cancel", func(t *testing.T) {
		entered := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"часть\"}}]}\n\n")
			w.(http.Flusher).Flush()
			close(entered)
			<-r.Context().Done() // The server would keep writing until the client gives up.
		}))
		defer srv.Close()

		c, err := New(Config{Endpoint: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		fragments := make(chan core.StreamEvent, 4)
		done := make(chan error, 1)
		go func() {
			done <- c.ChatStream(ctx, "demo", nil, nil, func(ev core.StreamEvent) error {
				fragments <- ev
				return nil
			})
		}()
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("the server never started streaming")
		}
		// The first fragment is already reported; only then the client gives up.
		select {
		case ev := <-fragments:
			if ev.Text != "часть" {
				t.Errorf("fragment = %+v", ev)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no fragment arrived before the cancellation")
		}
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("ChatStream() error = %v, want context.Canceled", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("cancelling the context did not stop ChatStream")
		}
	})

	t.Run("broken connection", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hijack, ok := w.(http.Hijacker)
			if !ok {
				t.Error("the test server cannot hijack the connection")
				return
			}
			conn, rw, err := hijack.Hijack()
			if err != nil {
				t.Errorf("hijack: %v", err)
				return
			}
			defer conn.Close()
			fmt.Fprint(rw, "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n\r\n")
			fmt.Fprint(rw, "data: {\"choices\":[{\"delta\":{\"content\":\"начало\"}}]}\n\n")
			rw.Flush()
			// The connection drops here, so the answer never completes.
		}))
		defer srv.Close()

		c, err := New(Config{Endpoint: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		if err := c.ChatStream(context.Background(), "demo", nil, nil, func(core.StreamEvent) error { return nil }); err == nil {
			t.Error("a dropped connection was reported as a complete answer")
		}
		if _, err := c.Chat(context.Background(), "demo", nil); err == nil {
			t.Error("Chat() accepted a dropped connection")
		}
	})
}

// TestChatStreamErrorCarriesBody pins that a failure answer keeps its reason:
// local servers explain a 400 only in the body, and a bare status line leaves
// the diagnosis lost.
func TestChatStreamErrorCarriesBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":{"message":"duplicate tool_call_id: call_0"}}`)
	}))
	defer srv.Close()
	client, err := New(Config{Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	err = client.ChatStream(context.Background(), "m", nil, nil, func(core.StreamEvent) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "duplicate tool_call_id") {
		t.Fatalf("err = %v", err)
	}
}

// TestRequestErrorCarriesBody pins the same for the buffered request path.
func TestRequestErrorCarriesBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":"Invalid API key"}`)
	}))
	defer srv.Close()
	client, err := New(Config{Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Models(context.Background())
	if err == nil || !strings.Contains(err.Error(), "Invalid API key") {
		t.Fatalf("err = %v", err)
	}
}

// TestReasoningEffortRidesTheRequest checks that the effort of the context
// lands in the wire format as reasoning_effort, and that a request without
// one carries no such field at all.
func TestReasoningEffortRidesTheRequest(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ок\"},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	c, err := New(Config{Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	ctx := core.WithReasoning(context.Background(), "high")
	if err := c.ChatStream(ctx, "demo", nil, nil, func(core.StreamEvent) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got["reasoning_effort"] != "high" {
		t.Errorf("reasoning_effort = %v, want high", got["reasoning_effort"])
	}
	// Without the effort in the context the field is absent.
	got = nil
	if err := c.ChatStream(context.Background(), "demo", nil, nil, func(core.StreamEvent) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, ok := got["reasoning_effort"]; ok {
		t.Errorf("the plain request carries reasoning_effort: %v", got["reasoning_effort"])
	}
}
