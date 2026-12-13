package providers

// This file tests the ChatGPT subscription provider wiring: the registry
// builds it from the "auth": "chatgpt" setting, routes its references, and
// refuses to build it without a token store.

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agentum/internal/chatgptauth"
	"agentum/internal/core"
	"agentum/internal/providers/resolver"
)

// chatGPTSettings parses a settings document whose only provider is the
// ChatGPT subscription one, pointing at the given endpoint.
func chatGPTSettings(t *testing.T, endpoint string) *resolver.Settings {
	t.Helper()
	body := fmt.Sprintf(`{"model":"chatgpt/gpt-5.1","providers":[{"name":"chatgpt","auth":"chatgpt","endpoint":%q,"local":false,"models":["gpt-5.1"]}]}`, endpoint)
	s, err := resolver.ParseSettings([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// chatGPTStore builds a token store with a valid sign-in.
func chatGPTStore(t *testing.T) *chatgptauth.Store {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	store, err := chatgptauth.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(chatgptauth.Tokens{
		AccessToken: "reg-access",
		AccountID:   "acct-9",
		ExpiresAt:   time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	return store
}

func TestChatGPTProviderRoutes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" {
			http.Error(w, "path", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"из подписки\"}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":3,\"output_tokens\":2}}}\n\n")
	}))
	defer srv.Close()
	registry, err := NewRegistry(chatGPTSettings(t, srv.URL), WithChatGPTAuth(chatGPTStore(t)))
	if err != nil {
		t.Fatal(err)
	}
	_, model, err := registry.Resolve("chatgpt/gpt-5.1")
	if err != nil || model != "gpt-5.1" {
		t.Fatalf("resolve: %v %q", err, model)
	}
	var acc core.Accumulator
	if err := registry.ChatStream(context.Background(), "chatgpt/gpt-5.1", []core.Message{{Role: "user", Content: "привет"}}, nil, acc.Add); err != nil {
		t.Fatal(err)
	}
	reply, err := acc.Message()
	if err != nil || reply.Content != "из подписки" {
		t.Fatalf("reply = %+v, %v", reply, err)
	}
	// The accounting saw the exact usage of the stream.
	snapshot := registry.Tracker().Snapshot()
	if len(snapshot) == 0 || snapshot[0].PromptTokens != 3 {
		t.Errorf("tracker = %+v", snapshot)
	}
}

func TestChatGPTProviderNeedsStore(t *testing.T) {
	_, err := NewRegistry(chatGPTSettings(t, "http://127.0.0.1:1"))
	if err == nil || !strings.Contains(err.Error(), "хранилище входа ChatGPT") {
		t.Errorf("err = %v, want the missing store refusal", err)
	}
}

func TestChatGPTDefaultModelsGuard(t *testing.T) {
	// The subscription provider has no place in the clients map, so the
	// default-provider model list must refuse it instead of panicking.
	registry, err := NewRegistry(chatGPTSettings(t, "http://127.0.0.1:1"), WithChatGPTAuth(chatGPTStore(t)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Models(context.Background()); err == nil || !strings.Contains(err.Error(), "списка моделей") {
		t.Errorf("err = %v, want the model list refusal", err)
	}
}
