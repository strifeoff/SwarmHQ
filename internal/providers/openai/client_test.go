package openai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"agentum/internal/core"
)

func TestNew(t *testing.T) {
	for _, base := range []string{"", "/v1", "ftp://127.0.0.1", "https://", "http://", "http://localhost@evil.test", "http://u@localhost", "http://localhost?a=b", "http://localhost/#x"} {
		if _, err := New(Config{Endpoint: base}); err == nil {
			t.Errorf("accepted %q", base)
		}
	}
	// Any HTTP(S) host is allowed now, not just the loopback.
	for _, base := range []string{"http://localhost", "https://[::1]:8080/v1", "http://127.1.2.3", "https://api.example.com/v1", "http://192.168.1.1:8080"} {
		c, err := New(Config{Endpoint: base})
		if err != nil {
			t.Fatalf("New(%q): %v", base, err)
		}
		if c.http.Timeout <= 0 || c.http.Transport.(*http.Transport).Proxy != nil {
			t.Error("expected timeout and no proxy")
		}
	}
}

func TestModelsAndChat(t *testing.T) {
	messages := []core.Message{{Role: "user", Content: "hello"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/models":
			io.WriteString(w, `{"data":[{"id":"b"},{"id":"a"}]}`)
		case "POST /v1/chat/completions":
			if r.Header.Get("Content-Type") != "application/json" {
				t.Error("expected JSON request")
			}
			var input struct {
				Model    string
				Messages []map[string]string
			}
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.Model != "b" || !reflect.DeepEqual(input.Messages, []map[string]string{{"role": "user", "content": "hello"}}) {
				t.Errorf("unexpected chat request: %+v (%v)", input, err)
			}
			io.WriteString(w, `{"choices":[{"message":{"content":"hi"}}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	for _, base := range []string{srv.URL, strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) + "/v1/"} {
		c, err := New(Config{Endpoint: base})
		if err != nil {
			t.Fatal(err)
		}
		ids, err := c.Models(context.Background())
		if err != nil || !reflect.DeepEqual(ids, []string{"b", "a"}) {
			t.Fatalf("Models: %v, %v", ids, err)
		}
		text, err := c.Chat(context.Background(), "b", messages)
		if err != nil || text != "hi" {
			t.Fatalf("Chat: %q, %v", text, err)
		}
	}
}

func TestBearerTokenFromEnv(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		io.WriteString(w, `{"data":[{"id":"m"}]}`)
	}))
	defer srv.Close()

	t.Setenv("AGENTUM_TEST_KEY", "secret123")
	c, err := New(Config{Endpoint: srv.URL, APIKeyEnv: "AGENTUM_TEST_KEY"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Models(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got != "Bearer secret123" {
		t.Errorf("Authorization = %q", got)
	}
	// An empty variable means no header, and rotating the key needs no restart.
	t.Setenv("AGENTUM_TEST_KEY", "")
	if _, err := c.Models(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got != "" {
		t.Errorf("Authorization after clearing the env = %q", got)
	}
	// A client without APIKeyEnv never sends a token, even when the variable
	// is set in the environment.
	plain, err := New(Config{Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plain.Models(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got != "" {
		t.Errorf("plain client sent Authorization = %q", got)
	}
}

// TestAPIKeyFunc checks the key supplied by a function — the keystore of the
// interface — and that the environment variable wins when both are set.
func TestAPIKeyFunc(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		io.WriteString(w, `{"data":[{"id":"m"}]}`)
	}))
	defer srv.Close()

	key := "sk-stored-123"
	c, err := New(Config{Endpoint: srv.URL, APIKeyFunc: func() string { return key }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Models(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got != "Bearer sk-stored-123" {
		t.Errorf("Authorization = %q", got)
	}
	// An empty func result means no header.
	key = ""
	if _, err := c.Models(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got != "" {
		t.Errorf("Authorization with an empty key = %q", got)
	}
	// The environment wins over the function, so exporting a key rotates it
	// without touching the store.
	t.Setenv("AGENTUM_TEST_FUNC_KEY", "sk-env-456")
	c2, err := New(Config{
		Endpoint:   srv.URL,
		APIKeyEnv:  "AGENTUM_TEST_FUNC_KEY",
		APIKeyFunc: func() string { return "sk-stored-ignored" },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c2.Models(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got != "Bearer sk-env-456" {
		t.Errorf("Authorization with env and func = %q", got)
	}
}

func TestFailures(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect/models":
			http.Redirect(w, r, "/followed", http.StatusFound)
		case "/followed":
			t.Error("redirect followed")
		case "/status/models":
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		case "/invalid/models":
			io.WriteString(w, "not JSON")
		default:
			io.WriteString(w, `{}`)
		}
	}))
	defer srv.Close()
	for _, root := range []string{"redirect", "status", "invalid", "missing"} {
		c, err := New(Config{Endpoint: srv.URL + "/" + root})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Models(context.Background()); err == nil {
			t.Errorf("%s: expected error", root)
		}
	}
	c, err := New(Config{Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Chat(context.Background(), "x", nil); err == nil {
		t.Error("accepted missing choices")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Models(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("expected cancellation, got %v", err)
	}
}
