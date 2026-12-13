package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"agentum/internal/core"
)

// chatRequest is the body the tests decode from /v1/chat/completions.
type chatRequest struct {
	Model    string          `json:"model"`
	Messages []core.Message  `json:"messages"`
	Tools    []core.ToolSpec `json:"tools"`
	Stream   bool            `json:"stream"`
}

// settingsFile writes a settings.json for the tests.
func settingsFile(t *testing.T, endpoint string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.json")
	body := fmt.Sprintf(`{"endpoint":%q,"model":""}`, endpoint)
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// stream writes Server-Sent Event lines and flushes after each one.
func stream(w http.ResponseWriter, lines ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	for _, line := range lines {
		// Each event ends with a blank line, as Server-Sent Events require.
		fmt.Fprintf(w, "%s\n\n", line)
		w.(http.Flusher).Flush()
	}
}

// recorder collects the chat requests of a test server.
type recorder struct {
	mu       sync.Mutex
	requests []chatRequest
}

func (r *recorder) add(req chatRequest) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, req)
	return len(r.requests)
}

func (r *recorder) all() []chatRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]chatRequest(nil), r.requests...)
}

func TestRunChatSession(t *testing.T) {
	var chats recorder
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/models":
			fmt.Fprint(w, `{"data":[{"id":"other"},{"id":"demo"}]}`)
		case "POST /v1/chat/completions":
			var req chatRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode chat request: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			n := chats.add(req)
			if n == 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			// The server ignores "stream" and answers with one JSON body.
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"choices":[{"message":{"content":"reply %d"}}]}`, n)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	input := strings.NewReader("before selection\n/models\n/use demo\nfirst\nfailed\nretry\n/new\nfresh\n/quit\n")
	var output bytes.Buffer
	if err := run(settingsFile(t, server.URL), input, &output, options{}); err != nil {
		t.Fatal(err)
	}
	server.Close() // Wait for all handlers before inspecting recorded requests.
	for _, text := range []string{"Сначала введите /models", "other", "Новый чат: demo", "reply 1", "Ошибка запроса:", "reply 3", "Чат очищен.", "reply 4"} {
		if !strings.Contains(output.String(), text) {
			t.Errorf("missing %q in output:\n%s", text, &output)
		}
	}
	if strings.Contains(output.String(), "Инструменты:") {
		t.Errorf("tools were offered without -demo-tools:\n%s", &output)
	}
	first := core.Message{Role: "user", Content: "first"}
	reply := core.Message{Role: "assistant", Content: "reply 1"}
	want := []chatRequest{
		{Model: "demo", Messages: []core.Message{first}, Stream: true},
		{Model: "demo", Messages: []core.Message{first, reply, {Role: "user", Content: "failed"}}, Stream: true},
		{Model: "demo", Messages: []core.Message{first, reply, {Role: "user", Content: "retry"}}, Stream: true},
		{Model: "demo", Messages: []core.Message{{Role: "user", Content: "fresh"}}, Stream: true},
	}
	if got := chats.all(); !reflect.DeepEqual(got, want) {
		t.Errorf("chat requests:\n got %+v\nwant %+v", got, want)
	}
}

func TestRunDemoTools(t *testing.T) {
	var chats recorder
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode chat request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if chats.add(req) == 1 {
			// The model narrates, then asks for the tool with its arguments
			// split across chunks.
			stream(w,
				`data: {"choices":[{"delta":{"content":"сейчас позову инструмент"}}]}`,
				`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"echo","arguments":"{\"te"}}]}}]}`,
				`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"xt\":\"привет\"}"}}]}}]}`,
				`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
				`data: [DONE]`,
			)
			return
		}
		stream(w,
			`data: {"choices":[{"delta":{"content":"инструмент вернул: привет"}}]}`,
			`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`,
			`data: [DONE]`,
		)
	}))
	t.Cleanup(server.Close)

	input := strings.NewReader("/use demo\nпривет\n/quit\n")
	var output bytes.Buffer
	if err := run(settingsFile(t, server.URL), input, &output, options{demoTools: true}); err != nil {
		t.Fatal(err)
	}
	server.Close()
	text := output.String()
	for _, want := range []string{"Инструменты: echo", "сейчас позову инструмент", "[инструмент] echo", "инструмент вернул: привет"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in output:\n%s", want, text)
		}
	}
	// The streamed answer is printed once, and the tool notice ends its line.
	if got := strings.Count(text, "инструмент вернул: привет"); got != 1 {
		t.Errorf("the answer was printed %d times:\n%s", got, text)
	}
	if !strings.Contains(text, "сейчас позову инструмент\n[инструмент] echo\n") {
		t.Errorf("the tool notice is not on its own line:\n%s", text)
	}

	got := chats.all()
	if len(got) != 2 {
		t.Fatalf("chat requests = %d, want 2:\n%+v", len(got), got)
	}
	if len(got[0].Tools) != 1 || got[0].Tools[0].Function.Name != "echo" || got[0].Tools[0].Function.Description == "" {
		t.Errorf("first request tools = %+v", got[0].Tools)
	}
	last := got[1].Messages
	if len(last) != 3 || last[2].Role != "tool" || last[2].ToolCallID != "call_1" || last[2].Content != "привет" {
		t.Errorf("second request = %+v, want the echo result as a tool message", last)
	}
	if len(last[1].ToolCalls) != 1 || last[1].ToolCalls[0].Name != "echo" || string(last[1].ToolCalls[0].Arguments) != `{"text":"привет"}` {
		t.Errorf("assistant call = %+v", last[1].ToolCalls)
	}
}

func TestRunStepLimit(t *testing.T) {
	var chats recorder
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode chat request: %v", err)
			return
		}
		chats.add(req)
		stream(w,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"echo","arguments":"{\"text\":\"снова\"}"}}]}}]}`,
			`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			`data: [DONE]`,
		)
	}))
	t.Cleanup(server.Close)

	input := strings.NewReader("/use demo\nзациклись\n/quit\n")
	var output bytes.Buffer
	if err := run(settingsFile(t, server.URL), input, &output, options{demoTools: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "лимит шагов исчерпан") {
		t.Errorf("missing the step limit message:\n%s", &output)
	}
	if got := len(chats.all()); got != core.DefaultMaxSteps {
		t.Errorf("provider called %d times, want the %d step limit", got, core.DefaultMaxSteps)
	}
}

func TestBuiltinTools(t *testing.T) {
	empty, root, err := builtinTools(false, "", nil)
	if err != nil || empty.Len() != 0 || root != "" {
		t.Fatalf("builtinTools(false) = %v, %q, %v", empty, root, err)
	}
	tools, _, err := builtinTools(true, "", nil)
	if err != nil || tools.Len() != 1 {
		t.Fatalf("builtinTools(true) = %v, %v", tools, err)
	}
	if got := tools.Names(); !reflect.DeepEqual(got, []string{"echo"}) {
		t.Errorf("Names() = %v", got)
	}

	dir := t.TempDir()
	ws, wsRoot, err := builtinTools(false, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ws.Len() != 11 {
		t.Errorf("workspace tools = %d, want 11: %v", ws.Len(), ws.Names())
	}
	if wsRoot == "" {
		t.Error("workspace root is empty")
	}
	both, _, err := builtinTools(true, dir, nil)
	if err != nil || both.Len() != 12 {
		t.Fatalf("builtinTools(true, dir) = %v, %v", both, err)
	}

	if _, _, err := builtinTools(false, filepath.Join(dir, "missing"), nil); err == nil {
		t.Error("accepted a missing workspace directory")
	}
}

// toolCallServer answers the first chat request with one tool call and the
// second with a plain text reply.
func toolCallServer(t *testing.T, chats *recorder, callName, callArgs string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode chat request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if chats.add(req) == 1 {
			stream(w,
				fmt.Sprintf(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":%q,"arguments":%q}}]}}]}`, callName, callArgs),
				`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
				`data: [DONE]`,
			)
			return
		}
		stream(w,
			`data: {"choices":[{"delta":{"content":"готово"}}]}`,
			`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`,
			`data: [DONE]`,
		)
	}))
}

func TestRunWorkspaceTool(t *testing.T) {
	var chats recorder
	server := toolCallServer(t, &chats, "read_file", `{"path":"notes.txt"}`)
	t.Cleanup(server.Close)

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("секретная заметка"), 0o600); err != nil {
		t.Fatal(err)
	}
	input := strings.NewReader("/use demo\nчто в заметке?\n/quit\n")
	var output bytes.Buffer
	if err := run(settingsFile(t, server.URL), input, &output, options{workspace: dir}); err != nil {
		t.Fatal(err)
	}
	server.Close()
	text := output.String()
	for _, want := range []string{"Рабочая область:", "Инструменты:", "read_file", "[инструмент] read_file", "готово"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in output:\n%s", want, text)
		}
	}
	got := chats.all()
	if len(got) != 2 {
		t.Fatalf("chat requests = %d, want 2", len(got))
	}
	last := got[1].Messages
	if len(last) != 3 || last[2].Role != "tool" || last[2].ToolCallID != "call_1" || !strings.Contains(last[2].Content, "секретная заметка") {
		t.Errorf("the file content did not reach the model: %+v", last)
	}
}

func TestRunCommandApproval(t *testing.T) {
	command := `echo hi > mark.txt`
	for _, test := range []struct {
		name    string
		reply   string // the line typed at the confirmation prompt
		autoYes bool
		ran     bool
	}{
		{"confirmed", "y", false, true},
		{"refused", "n", false, false},
		{"auto-approved", "", true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var chats recorder
			server := toolCallServer(t, &chats, "run_command", fmt.Sprintf(`{"command":%q}`, command))
			t.Cleanup(server.Close)

			dir := t.TempDir()
			input := strings.NewReader("/use demo\nзапусти команду\n" + test.reply + "\n/quit\n")
			var output bytes.Buffer
			opts := options{workspace: dir, autoApprove: test.autoYes}
			if err := run(settingsFile(t, server.URL), input, &output, opts); err != nil {
				t.Fatal(err)
			}
			server.Close()

			mark := filepath.Join(dir, "mark.txt")
			_, err := os.Stat(mark)
			if test.ran != (err == nil) {
				t.Fatalf("command ran = %v, want %v (stat: %v)", err == nil, test.ran, err)
			}
			if !test.autoYes {
				if !strings.Contains(output.String(), "Выполнить? [y/N]") {
					t.Errorf("missing the confirmation prompt:\n%s", output.String())
				}
			}
			last := chats.all()[1].Messages
			if len(last) != 3 || last[2].Role != "tool" {
				t.Fatalf("unexpected messages: %+v", last)
			}
			if test.ran && !strings.Contains(last[2].Content, "код выхода: 0") {
				t.Errorf("tool output = %q", last[2].Content)
			}
			if !test.ran && !strings.Contains(last[2].Content, "не подтвердил") {
				t.Errorf("refusal did not reach the model: %q", last[2].Content)
			}
		})
	}
}

// rawSettingsFile writes an arbitrary settings body for the tests.
func rawSettingsFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestRunMultiProvider walks two providers over one server: /models lists the
// server models plus the configured references of the other provider, a chat
// runs through "lan/demo", and /usage shows the accounting table.
func TestRunMultiProvider(t *testing.T) {
	var chats recorder
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/models":
			fmt.Fprint(w, `{"data":[{"id":"demo"}]}`)
		case "POST /v1/chat/completions":
			var req chatRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode chat request: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			chats.add(req)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"choices":[{"message":{"content":"ответ %s"}}],"usage":{"prompt_tokens":5,"completion_tokens":3}}`, req.Model)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	body := fmt.Sprintf(`{"model":"","providers":[
		{"name":"lan","endpoint":%q,"models":["demo"]},
		{"name":"cloud","endpoint":%q,"apiKeyEnv":"AGENTUM_NO_SUCH_KEY","models":["gpt-5"],"pricing":{"inputPer1M":2,"outputPer1M":6}}
	]}`, server.URL, server.URL)
	input := strings.NewReader("/models\n/use lan/demo\nпривет\n/usage\n/quit\n")
	var output bytes.Buffer
	if err := run(rawSettingsFile(t, body), input, &output, options{}); err != nil {
		t.Fatal(err)
	}
	server.Close()
	text := output.String()
	for _, want := range []string{"Провайдеры: lan, cloud", "demo", "cloud/gpt-5", "Новый чат: lan/demo", "ответ demo", "учёт токенов"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in output:\n%s", want, text)
		}
	}
	// The accounting table shows the provider, the model, and the request.
	usage := text[strings.LastIndex(text, "Провайдер"):]
	for _, want := range []string{"lan", "demo", "5", "3"} {
		if !strings.Contains(usage, want) {
			t.Errorf("usage table misses %q:\n%s", want, usage)
		}
	}
	got := chats.all()
	if len(got) != 1 || got[0].Model != "demo" {
		t.Errorf("chat requests = %+v", got)
	}
}

// TestRunFallback checks that a failing model is retried on the provider's
// fallback and that the user sees the switch.
func TestRunFallback(t *testing.T) {
	var chats recorder
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode chat request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		chats.add(req)
		if req.Model == "bad" {
			http.Error(w, "overloaded", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"choices":[{"message":{"content":"спасибо, %s"}}]}`, req.Model)
	}))
	t.Cleanup(server.Close)

	body := fmt.Sprintf(`{"providers":[{"name":"lan","endpoint":%q,"fallback":"good"}]}`, server.URL)
	input := strings.NewReader("/use bad\nпривет\n/quit\n")
	var output bytes.Buffer
	if err := run(rawSettingsFile(t, body), input, &output, options{}); err != nil {
		t.Fatal(err)
	}
	server.Close()
	text := output.String()
	if !strings.Contains(text, "Перехожу на резервную модель: good") {
		t.Errorf("missing the fallback notice:\n%s", text)
	}
	if !strings.Contains(text, "спасибо, good") {
		t.Errorf("missing the fallback answer:\n%s", text)
	}
	if strings.Contains(text, "Ошибка запроса:") {
		t.Errorf("the fallback failure leaked to the user:\n%s", text)
	}
	got := chats.all()
	if len(got) != 2 || got[0].Model != "bad" || got[1].Model != "good" {
		t.Errorf("chat requests = %+v", got)
	}
}

// TestRunSettingsErrors covers the settings validation surfaced by the CLI.
func TestRunSettingsErrors(t *testing.T) {
	for _, body := range []string{`{}`, `not json`, `{"providers":[{"name":"lan"}]}`} {
		if err := run(rawSettingsFile(t, body), strings.NewReader("/quit\n"), &bytes.Buffer{}, options{}); err == nil || !strings.Contains(err.Error(), "настройки:") {
			t.Errorf("run(%s) = %v, want a settings error", body, err)
		}
	}
}

// TestRunWorkspaceAgentFlow walks the agent loop through creating a file,
// finding it with search, and attempting to read a file outside the
// workspace. The escape attempt must come back to the model as an error.
func TestRunWorkspaceAgentFlow(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(filepath.Dir(dir), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	// One tool call per chat request, then a plain answer. Each step is a
	// group of SSE events sent as a single response.
	steps := [][]string{
		{
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"notes/todo.md\",\"content\":\"встречей во вторник\"}"}}]}}]}`,
			`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		},
		{
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c2","type":"function","function":{"name":"search","arguments":"{\"pattern\":\"вторник\"}"}}]}}]}`,
			`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		},
		{
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c3","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"../secret.txt\"}"}}]}}]}`,
			`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		},
	}
	var chats recorder
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode chat request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		n := chats.add(req)
		if n <= len(steps) {
			stream(w, append(steps[n-1], `data: [DONE]`)...)
			return
		}
		stream(w,
			`data: {"choices":[{"delta":{"content":"готово"}}]}`,
			`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`,
			`data: [DONE]`,
		)
	}))
	t.Cleanup(server.Close)

	input := strings.NewReader("/use demo\nсоздай заметку и найди её\n/quit\n")
	var output bytes.Buffer
	if err := run(settingsFile(t, server.URL), input, &output, options{workspace: dir}); err != nil {
		t.Fatal(err)
	}
	server.Close()

	// The file was created inside the workspace...
	data, err := os.ReadFile(filepath.Join(dir, "notes", "todo.md"))
	if err != nil || string(data) != "встречей во вторник" {
		t.Fatalf("created file = %q, %v", data, err)
	}
	// ...and nothing outside was touched.
	if got, err := os.ReadFile(outside); err != nil || string(got) != "secret" {
		t.Errorf("the outside file changed: %q, %v", got, err)
	}

	all := chats.all()
	if len(all) != 4 {
		t.Fatalf("chat requests = %d, want 4", len(all))
	}
	toolMsg := func(i int) string {
		msgs := all[i].Messages
		if len(msgs) == 0 || msgs[len(msgs)-1].Role != "tool" {
			t.Fatalf("request %d has no tool message: %+v", i+1, msgs)
		}
		return msgs[len(msgs)-1].Content
	}
	if got := toolMsg(1); !strings.Contains(got, "записано") || !strings.Contains(got, "notes/todo.md") {
		t.Errorf("write_file result = %q", got)
	}
	if got := toolMsg(2); !strings.Contains(got, "notes/todo.md:1") {
		t.Errorf("search did not find the created file: %q", got)
	}
	if got := toolMsg(3); !strings.Contains(got, "escapes the workspace root") {
		t.Errorf("the escape attempt was not blocked: %q", got)
	}
	if !strings.Contains(output.String(), "готово") {
		t.Errorf("the final answer is missing:\n%s", output.String())
	}
}
