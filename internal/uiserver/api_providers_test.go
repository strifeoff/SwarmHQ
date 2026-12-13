package uiserver

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentum/internal/keystore"
	"agentum/internal/providers/resolver"
)

// writeSettings puts the content into a temporary file and returns its path.
func writeSettings(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestProvidersView checks that the structured view describes the legacy
// settings file: one "lan" provider and the default model.
func TestProvidersView(t *testing.T) {
	path := writeSettings(t, `{"endpoint":"http://127.0.0.1:11434/v1","model":"lan/main"}`)
	f := newFixtureSettings(t, nil, nil, path)

	status, body := f.get(t, "/api/providers")
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	var view struct {
		Path      string                    `json:"path"`
		Model     string                    `json:"model"`
		Default   string                    `json:"default"`
		Providers []resolver.ProviderConfig `json:"providers"`
	}
	if err := json.Unmarshal([]byte(body), &view); err != nil {
		t.Fatal(err)
	}
	if view.Model != "lan/main" || view.Default != "lan" || len(view.Providers) != 1 {
		t.Fatalf("view = %+v", view)
	}
	if view.Providers[0].Name != "lan" || view.Providers[0].Endpoint != "http://127.0.0.1:11434/v1" {
		t.Errorf("provider = %+v", view.Providers[0])
	}
}

// TestProvidersSave adds a provider and a model through the form endpoint and
// checks the saved file, the parsed result, and the journal.
func TestProvidersSave(t *testing.T) {
	path := writeSettings(t, `{"endpoint":"http://127.0.0.1:11434/v1","model":""}`)
	f := newFixtureSettings(t, nil, nil, path)

	body := map[string]any{
		"model": "lan/qwen3",
		"providers": []map[string]any{
			{
				"name":      "lan",
				"endpoint":  "http://127.0.0.1:11434/v1",
				"models":    []string{"qwen3", "llama3"},
				"apiKeyEnv": "LAN_KEY",
				"pricing":   map[string]float64{"inputPer1M": 0.5, "outputPer1M": 1.5},
			},
		},
	}
	status, resp := f.post(t, "/api/providers", body)
	if status != 200 {
		t.Fatalf("status = %d: %s", status, resp)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	settings, err := resolver.ParseSettings(data)
	if err != nil {
		t.Fatalf("the saved file does not parse: %v\n%s", err, data)
	}
	providers := settings.Providers()
	if len(providers) != 1 {
		t.Fatalf("providers = %+v", providers)
	}
	cfg := providers[0]
	if cfg.Name != "lan" || cfg.APIKeyEnv != "LAN_KEY" || settings.Model() != "lan/qwen3" {
		t.Errorf("saved = %+v, model = %q", cfg, settings.Model())
	}
	if len(cfg.Models) != 2 || cfg.Models[0] != "qwen3" {
		t.Errorf("models = %v", cfg.Models)
	}
	if cfg.Pricing.InputPer1M != 0.5 || cfg.Pricing.OutputPer1M != 1.5 {
		t.Errorf("pricing = %+v", cfg.Pricing)
	}
	found := false
	for _, ev := range f.journal.Snapshot() {
		if ev.Kind == "settings_updated" && ev.Payload["path"] == path {
			found = true
		}
	}
	if !found {
		t.Error("the journal misses the settings_updated event")
	}
	// The view now reflects the saved state.
	status, resp = f.get(t, "/api/providers")
	if status != 200 || !strings.Contains(resp, `"qwen3"`) {
		t.Errorf("view after save: %d %s", status, resp)
	}
}

// TestProvidersRefusals checks that an invalid form never reaches the file:
// an empty list, a duplicate name, and a missing endpoint are refused, and a
// run without a settings path refuses both endpoints.
func TestProvidersRefusals(t *testing.T) {
	path := writeSettings(t, `{"endpoint":"http://127.0.0.1:11434/v1","model":""}`)
	f := newFixtureSettings(t, nil, nil, path)

	status, _ := f.post(t, "/api/providers", map[string]any{"providers": []any{}})
	if status != 400 {
		t.Errorf("empty list: status = %d, want 400", status)
	}
	dup := map[string]any{"providers": []map[string]any{
		{"name": "lan", "endpoint": "http://127.0.0.1:1/v1"},
		{"name": "lan", "endpoint": "http://127.0.0.1:2/v1"},
	}}
	if status, _ := f.post(t, "/api/providers", dup); status != 400 {
		t.Errorf("duplicate name: status = %d, want 400", status)
	}
	noEndpoint := map[string]any{"providers": []map[string]any{{"name": "lan"}}}
	if status, _ := f.post(t, "/api/providers", noEndpoint); status != 400 {
		t.Errorf("missing endpoint: status = %d, want 400", status)
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 || string(data) != `{"endpoint":"http://127.0.0.1:11434/v1","model":""}` {
		t.Errorf("the refused saves touched the file: %q, %v", data, err)
	}

	plain := newFixture(t, nil, nil)
	if status, _ := plain.get(t, "/api/providers"); status != 409 {
		t.Errorf("GET without a path: status = %d, want 409", status)
	}
	if status, _ := plain.post(t, "/api/providers", dup); status != 409 {
		t.Errorf("POST without a path: status = %d, want 409", status)
	}
}

// TestProvidersGuarded checks that the endpoints sit behind the session token.
func TestProvidersGuarded(t *testing.T) {
	f := newFixtureSettings(t, nil, nil, writeSettings(t, `{"endpoint":"http://127.0.0.1:11434/v1","model":""}`))
	resp, err := f.http.Client().Get(f.http.URL + "/api/providers")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status without a token = %d, want 401", resp.StatusCode)
	}
}

// TestProviderKeysSave checks the key flow: the raw key travels to the local
// keystore, never into the settings file; the view reports hasApiKey without
// the key itself; an empty key clears the stored one.
func TestProviderKeysSave(t *testing.T) {
	path := writeSettings(t, `{"endpoint":"http://127.0.0.1:11434/v1","model":""}`)
	f := newFixtureSettings(t, nil, nil, path)
	store, err := keystore.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.server.keystore = store

	body := map[string]any{
		"model": "lan/qwen3",
		"providers": []map[string]any{
			{"name": "lan", "endpoint": "http://127.0.0.1:11434/v1", "apiKey": "sk-strata-secret"},
		},
	}
	if status, resp := f.post(t, "/api/providers", body); status != 200 {
		t.Fatalf("status = %d: %s", status, resp)
	}
	if got := store.Get("lan"); got != "sk-strata-secret" {
		t.Errorf("store.Get(lan) = %q", got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "sk-strata-secret") {
		t.Errorf("the settings file carries the key:\n%s", data)
	}

	// The view reports the key flag, never the key.
	status, resp := f.get(t, "/api/providers")
	if status != 200 || !strings.Contains(resp, `"hasApiKey":true`) || strings.Contains(resp, "sk-strata-secret") {
		t.Errorf("view: %d %s", status, resp)
	}

	// An empty key clears the stored one.
	clear := map[string]any{
		"providers": []map[string]any{
			{"name": "lan", "endpoint": "http://127.0.0.1:11434/v1", "apiKey": ""},
		},
	}
	if status, resp := f.post(t, "/api/providers", clear); status != 200 {
		t.Fatalf("clear: status = %d: %s", status, resp)
	}
	if got := store.Get("lan"); got != "" {
		t.Errorf("store after clearing = %q", got)
	}
}

// TestProvidersSaveWithRestart checks that a save with restart fires the
// restart hook in the current contour.
func TestProvidersSaveWithRestart(t *testing.T) {
	path := writeSettings(t, `{"endpoint":"http://127.0.0.1:11434/v1","model":""}`)
	f := newFixtureSettings(t, nil, nil, path)
	f.server.contour = "dev"
	old := restartDelay
	restartDelay = time.Millisecond
	t.Cleanup(func() { restartDelay = old })
	done := make(chan string, 1)
	f.server.restart = func(contour string) { done <- contour }

	body := map[string]any{
		"restart": true,
		"providers": []map[string]any{
			{"name": "lan", "endpoint": "http://127.0.0.1:11434/v1"},
		},
	}
	if status, resp := f.post(t, "/api/providers", body); status != 200 {
		t.Fatalf("status = %d: %s", status, resp)
	}
	select {
	case got := <-done:
		if got != "dev" {
			t.Errorf("restart hook got %q, want dev", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the restart never fired")
	}
}
