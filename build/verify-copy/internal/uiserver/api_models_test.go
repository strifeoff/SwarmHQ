package uiserver

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentum/internal/keystore"
)

// TestProviderModelsFetches checks that the endpoint returns the model list
// the provider serves.
func TestProviderModelsFetches(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"qwen3"},{"id":"llama3"}]}`)
	}))
	defer server.Close()

	f := newFixture(t, nil, nil)
	status, body := f.post(t, "/api/providers/models", map[string]string{
		"endpoint": server.URL + "/v1",
	})
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	for _, want := range []string{`"qwen3"`, `"llama3"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the list misses %s: %s", want, body)
		}
	}
}

// TestProviderModelsRefusals checks the broken asks: an empty and a malformed
// endpoint are refused before any request, and a server that does not answer
// models is a bad gateway.
func TestProviderModelsRefusals(t *testing.T) {
	f := newFixture(t, nil, nil)
	if status, _ := f.post(t, "/api/providers/models", map[string]string{"endpoint": "  "}); status != 400 {
		t.Errorf("empty endpoint: status = %d, want 400", status)
	}
	if status, _ := f.post(t, "/api/providers/models", map[string]string{"endpoint": "ftp://example.com"}); status != 400 {
		t.Errorf("non-HTTP endpoint: status = %d, want 400", status)
	}

	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no models here", http.StatusInternalServerError)
	}))
	defer broken.Close()
	if status, body := f.post(t, "/api/providers/models", map[string]string{"endpoint": broken.URL + "/v1"}); status != 502 {
		t.Errorf("broken server: status = %d, want 502: %s", status, body)
	}
}

// TestProviderModelsKeyHints checks the two key messages: a named variable
// that is not set is reported before the request, and a server that refuses
// the authorization gets the hint about the API key.
func TestProviderModelsKeyHints(t *testing.T) {
	f := newFixture(t, nil, nil)
	t.Setenv("AGENTUM_TEST_MISSING_KEY", "")
	status, body := f.post(t, "/api/providers/models", map[string]string{
		"endpoint":  "http://127.0.0.1:1/v1",
		"apiKeyEnv": "AGENTUM_TEST_MISSING_KEY",
	})
	if status != 400 || !strings.Contains(body, "AGENTUM_TEST_MISSING_KEY") {
		t.Errorf("unset variable: status = %d, body = %s", status, body)
	}

	denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no", http.StatusUnauthorized)
	}))
	defer denied.Close()
	t.Setenv("AGENTUM_TEST_PRESENT_KEY", "wrong-key")
	status, body = f.post(t, "/api/providers/models", map[string]string{
		"endpoint":  denied.URL + "/v1",
		"apiKeyEnv": "AGENTUM_TEST_PRESENT_KEY",
	})
	if status != 502 || !strings.Contains(body, "API-ключ") || !strings.Contains(body, "AGENTUM_TEST_PRESENT_KEY") {
		t.Errorf("refused authorization: status = %d, body = %s", status, body)
	}
}

// TestProviderModelsGuarded checks that the endpoint sits behind the
// session-token guard.
func TestProviderModelsGuarded(t *testing.T) {
	f := newFixture(t, nil, nil)
	resp, err := f.http.Client().Post(f.http.URL+"/api/providers/models", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status without a token = %d, want 401", resp.StatusCode)
	}
}

// TestProviderModelsTransientKey checks that a key typed in the form (not
// saved yet) is used for the fetch, and that a stored key is used when the
// form sends only the provider name.
func TestProviderModelsTransientKey(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		fmt.Fprint(w, `{"data":[{"id":"m"}]}`)
	}))
	defer srv.Close()

	f := newFixture(t, nil, nil)
	status, body := f.post(t, "/api/providers/models", map[string]any{
		"endpoint": srv.URL + "/v1",
		"provider": "lan",
		"apiKey":   "sk-typed-123",
	})
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	if got != "Bearer sk-typed-123" {
		t.Errorf("Authorization = %q", got)
	}

	store, err := keystore.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set("lan", "sk-stored-456"); err != nil {
		t.Fatal(err)
	}
	f.server.keystore = store
	got = ""
	status, body = f.post(t, "/api/providers/models", map[string]any{
		"endpoint": srv.URL + "/v1",
		"provider": "lan",
	})
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	if got != "Bearer sk-stored-456" {
		t.Errorf("Authorization with a stored key = %q", got)
	}
}
