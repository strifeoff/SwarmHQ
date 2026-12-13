package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// syncBuffer collects what the run prints while it serves.
type syncBuffer struct {
	mu   sync.Mutex
	text strings.Builder
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.Write(p)
}

func (b *syncBuffer) snapshot() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.String()
}

// modelServer answers the OpenAI-compatible API the interface talks to: one
// streamed completion split into fragments.
func modelServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/models":
			fmt.Fprint(w, `{"data":[{"id":"demo"}]}`)
		case "POST /v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher := w.(http.Flusher)
			for _, line := range []string{
				`data: {"choices":[{"delta":{"content":"привет"}}]}`,
				`data: {"choices":[{"delta":{"content":", мир"}}]}`,
				`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`,
				`data: [DONE]`,
			} {
				fmt.Fprintf(w, "%s\n\n", line)
				flusher.Flush()
			}
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// TestRunServesTheInterface starts the whole program against a local model
// server: it prints the link with the token, serves the front end, streams an
// answer over /api/chat, and stops when the context is cancelled.
func TestRunServesTheInterface(t *testing.T) {
	model := modelServer(t)
	dir := t.TempDir()
	settings := filepath.Join(dir, "settings.json")
	body := fmt.Sprintf(`{"endpoint":%q,"model":"demo"}`, model.URL)
	if err := os.WriteFile(settings, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	// The roles live in the settings directory: a chat without a roles.json
	// starts empty; this one writes the three typical roles up front.
	seed := `{"version":1,"roles":[{"name":"оркестратор","main":true},{"name":"кодер"},{"name":"поисковик"}]}`
	if err := os.WriteFile(filepath.Join(dir, "roles.json"), []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}

	out := &syncBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, out, options{config: settings, addr: "127.0.0.1:0", noOpen: true})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("run() = %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("the interface did not stop")
		}
	})

	link := waitForLine(t, out, func(line string) bool { return strings.HasPrefix(line, "http://127.0.0.1:") })
	parsed, err := url.Parse(strings.TrimSpace(link))
	if err != nil {
		t.Fatalf("parse %q: %v", link, err)
	}
	token := parsed.Fragment
	if !strings.HasPrefix(token, "token=") || len(token) <= len("token=") {
		t.Fatalf("the link carries no token: %q", link)
	}
	token = strings.TrimPrefix(token, "token=")
	base := parsed.Scheme + "://" + parsed.Host

	// The front end is served without a token, the API is not.
	resp, err := http.Get(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(page), "Agentum") {
		t.Errorf("GET / = %d", resp.StatusCode)
	}
	if resp, err := http.Get(base + "/api/slots"); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("GET /api/slots without a token = %d", resp.StatusCode)
		}
	}

	var slots struct {
		Slots []struct {
			Role  string `json:"role"`
			Model string `json:"model"`
		} `json:"slots"`
	}
	if code, payload := request(t, base+"/api/slots", token, http.MethodGet, ""); code != http.StatusOK {
		t.Fatalf("GET /api/slots = %d %s", code, payload)
	} else if err := json.Unmarshal([]byte(payload), &slots); err != nil {
		t.Fatal(err)
	}
	if len(slots.Slots) != 3 {
		t.Fatalf("slots = %+v, want the three seeded roles", slots.Slots)
	}
	found := false
	for _, slot := range slots.Slots {
		if slot.Model != "demo" {
			t.Errorf("slot %q model = %q", slot.Role, slot.Model)
		}
		if slot.Role == "оркестратор" {
			found = true
		}
	}
	if !found {
		t.Error("the seeded roles miss the orchestrator")
	}

	// The chat goes to the main role.
	code, payload := request(t, base+"/api/chat", token, http.MethodPost, `{"prompt":"привет"}`)
	if code != http.StatusOK {
		t.Fatalf("POST /api/chat = %d %s", code, payload)
	}
	for _, want := range []string{"event: ready", "event: delta", "привет", ", мир", "event: done"} {
		if !strings.Contains(payload, want) {
			t.Errorf("the answer stream misses %q:\n%s", want, payload)
		}
	}
	if text := out.snapshot(); !strings.Contains(text, "Останов: Ctrl+C") {
		t.Errorf("the run did not tell how to stop:\n%s", text)
	}
}

// request performs one API call and returns the status and the body.
func request(t *testing.T, url, token, method, body string) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Agentum-Token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(data)
}

// waitForLine waits for the run to print a line the predicate accepts and
// returns it.
func waitForLine(t *testing.T, out *syncBuffer, accept func(string) bool) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, line := range strings.Split(out.snapshot(), "\n") {
			if accept(line) {
				return line
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the run never printed the wanted line:\n%s", out.snapshot())
	return ""
}
