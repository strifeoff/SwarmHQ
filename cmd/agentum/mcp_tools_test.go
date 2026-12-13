package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"agentum/internal/core"
)

// toolRecorder remembers the tools the model was offered.
type toolRecorder struct {
	mu    sync.Mutex
	tools []core.ToolSpec
}

func (r *toolRecorder) add(tools []core.ToolSpec) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tools = tools
}

func (r *toolRecorder) names() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.tools))
	for _, spec := range r.tools {
		out = append(out, spec.Function.Name)
	}
	return out
}

// containsValue reports whether the list holds the value.
func containsValue(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// TestMCPToolIsOfferedToTheModel checks that a configured server adds its tool to
// the request the model receives, which is what makes the tool usable at all.
func TestMCPToolIsOfferedToTheModel(t *testing.T) {
	program := buildFakeServer(t)
	var recorder toolRecorder
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"demo"}]}`)
		case "/v1/chat/completions":
			var req struct {
				Tools []core.ToolSpec `json:"tools"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			recorder.add(req.Tools)
			fmt.Fprint(w, `{"choices":[{"message":{"content":"готово"}}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	var output bytes.Buffer
	input := strings.NewReader("/use demo\nвопрос\n/quit\n")
	if err := run(mcpSettings(t, server.URL, program), input, &output, options{}); err != nil {
		t.Fatal(err)
	}
	if !containsValue(recorder.names(), "mcp_zametki_read_note") {
		t.Fatalf("инструмент MCP не предложен модели: %v\n%s", recorder.names(), output.String())
	}
}

// TestMCPHelpers checks the helpers on their own, so a failure of the command is
// told apart from a failure of the pool.
func TestMCPHelpers(t *testing.T) {
	pool, err := mcpPool([]byte(`{"mcpServers":{"demo":{"command":"нет-такой"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if pool.Empty() {
		t.Fatal("пул не должен быть пустым")
	}
	var output bytes.Buffer
	mcpCommand(pool, &output)
	if !strings.Contains(output.String(), "demo") {
		t.Fatalf("вывод = %q", output.String())
	}

	empty, err := mcpPool([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	defer empty.Close()
	output.Reset()
	mcpCommand(empty, &output)
	if !strings.Contains(output.String(), "не настроены") {
		t.Fatalf("вывод пустого пула = %q", output.String())
	}
}

// TestExplainMCPErrors checks that a failure is printed line by line, and that a
// nil error prints nothing.
func TestExplainMCPErrors(t *testing.T) {
	var output bytes.Buffer
	explainMCPErrors(nil, &output)
	if output.Len() != 0 {
		t.Fatalf("вывод = %q", output.String())
	}
	explainMCPErrors(fmt.Errorf("первый: беда; второй: тоже"), &output)
	text := output.String()
	for _, want := range []string{"первый", "второй", "установлена"} {
		if !strings.Contains(text, want) {
			t.Errorf("в выводе нет %q:\n%s", want, text)
		}
	}
}
