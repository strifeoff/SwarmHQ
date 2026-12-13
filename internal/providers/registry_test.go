package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"agentum/internal/core"
	"agentum/internal/policy"
	"agentum/internal/providers/openai"
	"agentum/internal/providers/resolver"
)

// chatServer answers /v1/models and /v1/chat/completions; the model "bad"
// always fails with 503.
func chatServer(t *testing.T, models *[]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprintf(w, `{"data":[{"id":%q}]}`, (*models)[0])
		case "/v1/chat/completions":
			var req struct {
				Model string `json:"model"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode request: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if req.Model == "bad" {
				http.Error(w, "overloaded", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"choices":[{"message":{"content":"ответ на %s"}}]}`, req.Model)
		default:
			http.NotFound(w, r)
		}
	}))
}

func registryFor(t *testing.T, body string) *Registry {
	t.Helper()
	settings, err := resolver.ParseSettings([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewRegistry(settings)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRegistryRoutesAndAccounts(t *testing.T) {
	models := []string{"demo"}
	srv := chatServer(t, &models)
	defer srv.Close()
	r := registryFor(t, fmt.Sprintf(`{"providers":[
		{"name":"lan","endpoint":%q},
		{"name":"cloud","endpoint":%q,"models":["gpt-5","mini"]}
	]}`, srv.URL, srv.URL))

	// Resolve returns the concrete model without the prefix.
	p, model, err := r.Resolve("lan/qwen3")
	if err != nil || p == nil || model != "qwen3" {
		t.Fatalf("Resolve: %v, %q, %v", p, model, err)
	}
	if _, _, err := r.Resolve(""); err == nil {
		t.Error("accepted an empty reference")
	}

	ids, err := r.Models(context.Background())
	if err != nil || len(ids) != 1 || ids[0] != "demo" {
		t.Fatalf("Models: %v, %v", ids, err)
	}
	if got := r.Alternates(); strings.Join(got, ",") != "cloud/gpt-5,cloud/mini" {
		t.Errorf("Alternates = %v", got)
	}
	if r.DefaultName() != "lan" || r.DefaultEndpoint() != srv.URL {
		t.Errorf("default = %q %q", r.DefaultName(), r.DefaultEndpoint())
	}

	var acc core.Accumulator
	if err := r.ChatStream(context.Background(), "cloud/gpt-5", []core.Message{{Role: "user", Content: "привет"}}, nil, acc.Add); err != nil {
		t.Fatal(err)
	}
	reply, err := acc.Message()
	if err != nil || reply.Content != "ответ на gpt-5" {
		t.Fatalf("reply: %+v, %v", reply, err)
	}
	report := r.UsageReport()
	if !strings.Contains(report, "cloud") || !strings.Contains(report, "gpt-5") {
		t.Errorf("usage report:\n%s", report)
	}
	// The buffered Chat path is routed and accounted too.
	text, err := r.Chat(context.Background(), "lan/demo", nil)
	if err != nil || text != "ответ на demo" {
		t.Errorf("Chat: %q, %v", text, err)
	}
}

func TestRegistryFallback(t *testing.T) {
	models := []string{"demo"}
	srv := chatServer(t, &models)
	defer srv.Close()
	r := registryFor(t, fmt.Sprintf(`{"providers":[{"name":"lan","endpoint":%q,"fallback":"lan/good"}]}`, srv.URL))

	var switches [][2]string
	r.SetFallbackNotifier(func(from, to string) { switches = append(switches, [2]string{from, to}) })

	var acc core.Accumulator
	if err := r.ChatStream(context.Background(), "bad", []core.Message{{Role: "user", Content: "привет"}}, nil, acc.Add); err != nil {
		t.Fatal(err)
	}
	reply, err := acc.Message()
	if err != nil || reply.Content != "ответ на good" {
		t.Fatalf("reply: %+v, %v", reply, err)
	}
	if len(switches) != 1 || switches[0] != [2]string{"bad", "lan/good"} {
		t.Errorf("notifier calls = %v", switches)
	}
	// Both attempts are accounted: the failed one and the fallback.
	report := r.UsageReport()
	if !strings.Contains(report, "good") {
		t.Errorf("usage report misses the fallback model:\n%s", report)
	}
}

func TestRegistryFallbackSkipsSelfAndReportsBothErrors(t *testing.T) {
	models := []string{"demo"}
	srv := chatServer(t, &models)
	defer srv.Close()
	// The fallback resolves to the same model, so it must be skipped.
	r := registryFor(t, fmt.Sprintf(`{"providers":[{"name":"lan","endpoint":%q,"fallback":"bad"}]}`, srv.URL))
	var notified bool
	r.SetFallbackNotifier(func(string, string) { notified = true })
	err := r.ChatStream(context.Background(), "bad", nil, nil, func(core.StreamEvent) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("ChatStream: %v, want the original 503", err)
	}
	if notified {
		t.Error("notified about a self-referencing fallback")
	}
}

func TestNewRegistryRejectsBadEndpoint(t *testing.T) {
	if _, err := NewRegistry(mustSettings(t, `{"providers":[{"name":"lan","endpoint":"ftp://x"}]}`)); err == nil {
		t.Error("accepted a non-HTTP endpoint")
	}
}

func TestRegistryChatStreamUsage(t *testing.T) {
	models := []string{"demo"}
	srv := chatServer(t, &models)
	defer srv.Close()
	// The model "bad" always fails with 503, so the fallback carries the answer.
	r := registryFor(t, fmt.Sprintf(`{"providers":[{"name":"lan","endpoint":%q,"fallback":"lan/good"}]}`, srv.URL))
	messages := []core.Message{{Role: "user", Content: "привет"}}

	var acc core.Accumulator
	var got openai.Usage
	reports := 0
	err := r.ChatStreamUsage(context.Background(), "bad", messages, nil, acc.Add, func(u openai.Usage) {
		got, reports = u, reports+1
	})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := acc.Message()
	if err != nil || reply.Content != "ответ на good" {
		t.Fatalf("reply: %+v, %v", reply, err)
	}
	// Both attempts report their tokens; the last report is the successful one.
	if reports != 2 {
		t.Errorf("usage reported %d times, want 2 (failed attempt plus fallback)", reports)
	}
	want := openai.Usage{
		PromptTokens:     core.MessagesTokens(messages),
		CompletionTokens: core.EstimateTokens("ответ на good"),
	}
	if got != want {
		t.Errorf("reported %v, want %+v", got, want)
	}
	// The accounting table sees both attempts as well.
	report := r.UsageReport()
	if !strings.Contains(report, "good") {
		t.Errorf("usage report misses the fallback model:\n%s", report)
	}
}

func mustSettings(t *testing.T, body string) *resolver.Settings {
	t.Helper()
	s, err := resolver.ParseSettings([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestRegistryFallbackPolicyDenied is the main promise of the data policy at
// the router: when the request carries the gate of a project policy, a
// fallback to a forbidden provider is refused before it leaves, and the fake
// cloud server receives zero requests.
func TestRegistryFallbackPolicyDenied(t *testing.T) {
	var cloudMu sync.Mutex
	var cloudRequests int
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cloudMu.Lock()
		cloudRequests++
		cloudMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"из облака"}}]}`)
	}))
	t.Cleanup(cloud.Close)

	models := []string{"demo"}
	lan := chatServer(t, &models) // the model "bad" fails with 503 here
	t.Cleanup(lan.Close)

	r := registryFor(t, fmt.Sprintf(`{"providers":[
		{"name":"lan","endpoint":%q,"fallback":"openai/gpt-5"},
		{"name":"openai","endpoint":%q,"local":false}
	]}`, lan.URL, cloud.URL))

	ctx := policy.WithFallbackCheck(context.Background(), func(info policy.ProviderInfo) error {
		if !info.Local {
			return errors.New("облачный провайдер запрещён политикой проекта")
		}
		return nil
	})
	var acc core.Accumulator
	err := r.ChatStream(ctx, "bad", []core.Message{{Role: "user", Content: "привет"}}, nil, acc.Add)
	if err == nil || !strings.Contains(err.Error(), "503") || !strings.Contains(err.Error(), "запрещён") {
		t.Fatalf("ChatStream = %v, want the original failure and the policy refusal", err)
	}
	cloudMu.Lock()
	hits := cloudRequests
	cloudMu.Unlock()
	if hits != 0 {
		t.Errorf("the cloud server received %d requests, want 0", hits)
	}
	// Without the gate on the context the fallback works as before.
	var acc2 core.Accumulator
	if err := r.ChatStream(context.Background(), "bad", nil, nil, acc2.Add); err != nil {
		t.Fatalf("the ungated request failed: %v", err)
	}
}

// TestRegistryProviderFor checks the provider identity the project data
// policy checks against: the explicit "local" mark wins over the address.
func TestRegistryProviderFor(t *testing.T) {
	r := registryFor(t, `{"providers":[
		{"name":"lan","endpoint":"http://127.0.0.1:11434/v1"},
		{"name":"cloud","endpoint":"https://cloud.example.com/v1"},
		{"name":"marked","endpoint":"https://example.com/v1","local":true}
	]}`)
	if info, err := r.ProviderFor("cloud/gpt-5"); err != nil || info.Name != "cloud" || info.Local {
		t.Errorf("ProviderFor(cloud) = %+v, %v", info, err)
	}
	if info, err := r.ProviderFor("lan/qwen3"); err != nil || !info.Local {
		t.Errorf("ProviderFor(lan) = %+v, %v", info, err)
	}
	if info, err := r.ProviderFor("marked/model"); err != nil || !info.Local {
		t.Errorf("ProviderFor(marked) = %+v, %v, want the explicit local mark", info, err)
	}
	if _, err := r.ProviderFor(""); err == nil {
		t.Error("ProviderFor accepted an empty reference")
	}
	if infos := r.ProviderInfos(); len(infos) != 3 || infos[0].Name != "lan" {
		t.Errorf("ProviderInfos = %+v", infos)
	}
}

// TestRegistryKeySource checks that a registry built with a key source sends
// the stored Bearer key of each provider, and that an exported environment
// variable still wins over it.
func TestRegistryKeySource(t *testing.T) {
	var got map[string]string
	mu := sync.Mutex{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		if got == nil {
			got = map[string]string{}
		}
		got[r.Host] = r.Header.Get("Authorization")
		mu.Unlock()
		fmt.Fprint(w, `{"data":[{"id":"m"}]}`)
	}))
	defer srv.Close()

	stored := map[string]string{"lan": "sk-lan-123"}
	settings, err := resolver.ParseSettings([]byte(fmt.Sprintf(
		`{"model":"lan/m","providers":[{"name":"lan","endpoint":%q}]}`, srv.URL)))
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewRegistry(settings, WithKeySource(func(name string) string { return stored[name] }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Models(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	auth := got[srv.URL[len("http://"):]]
	mu.Unlock()
	if auth != "Bearer sk-lan-123" {
		t.Errorf("Authorization = %q, want the stored key", auth)
	}

	// An exported variable wins: rotation without touching the store.
	t.Setenv("AGENTUM_REGISTRY_KEY", "sk-env-456")
	settings2, err := resolver.ParseSettings([]byte(fmt.Sprintf(
		`{"model":"lan/m","providers":[{"name":"lan","endpoint":%q,"apiKeyEnv":"AGENTUM_REGISTRY_KEY"}]}`, srv.URL)))
	if err != nil {
		t.Fatal(err)
	}
	r2, err := NewRegistry(settings2, WithKeySource(func(name string) string { return stored[name] }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r2.Models(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	auth = got[srv.URL[len("http://"):]]
	mu.Unlock()
	if auth != "Bearer sk-env-456" {
		t.Errorf("Authorization = %q, want the environment key", auth)
	}
}
