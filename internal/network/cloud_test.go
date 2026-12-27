package network

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentum/internal/core"
	"agentum/internal/gateway"
	"agentum/internal/mesh"
	"agentum/internal/providers"
	"agentum/internal/providers/openai"
	"agentum/internal/providers/resolver"
)

type fakeAPI func(*http.Request) (*http.Response, error)

func (f fakeAPI) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func cloudManager(t *testing.T, dir string) *Manager {
	t.Helper()
	s, err := resolver.ParseSettings([]byte(`{"providers":[{"name":"api","endpoint":"https://api.openai.com/v1","models":["test","unlisted"],"pricing":{"inputPer1M":1,"outputPer1M":2}},{"name":"claude","auth":"anthropic","models":["demo"]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	reg, err := providers.NewRegistry(s)
	if err != nil {
		t.Fatal(err)
	}
	m := New(dir, s, reg, func(name string) string { return "private-key-" + name })
	t.Cleanup(m.Close)
	return m
}

func TestCloudEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 14*time.Second)
	defer cancel()
	keys, err := gateway.Open(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(keys.Close)
	issue := func(kind, id string) string {
		key, err := keys.Change(gateway.Principal{Kind: kind, ID: id, Group: "home"}, false)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	g := gateway.New(keys)
	g.Foreman = "host/api/test"
	server := httptest.NewServer(g.Handler())
	t.Cleanup(server.Close)
	hostDir := t.TempDir()
	host := cloudManager(t, hostDir)
	var calls atomic.Int32
	host.cloudTransport = fakeAPI(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		data, _ := io.ReadAll(r.Body)
		var body struct {
			Model      string          `json:"model"`
			Max        int             `json:"max_tokens"`
			Completion int             `json:"max_completion_tokens"`
			Options    map[string]bool `json:"stream_options"`
		}
		if json.Unmarshal(data, &body) != nil || strings.Contains(string(data), "ag_client_") {
			t.Error("wrong forwarded body")
		}
		status := 200
		kind, answer := "application/json", ""
		switch body.Model {
		case "test":
			if r.Header.Get("Authorization") != "Bearer private-key-api" || r.URL.Path != "/v1/chat/completions" || body.Completion <= 0 || body.Completion >= 100 || !body.Options["include_usage"] {
				t.Error("wrong API request or output limit")
			}
			kind = "text/event-stream"
			answer = "data: " + `{"choices":[{"delta":{"content":"streamed"},"finish_reason":"stop"}]}` + "\n\ndata: " + `{"choices":[],"usage":{"prompt_tokens":70,"completion_tokens":30}}` + "\n\ndata: [DONE]\n\n"
		case "demo":
			if r.Header.Get("x-api-key") != "private-key-claude" || r.URL.Path != "/v1/messages" || body.Max <= 0 || body.Max >= 200 {
				t.Error("wrong Claude request")
			}
			answer = `{"content":[{"type":"text","text":"claude reply"}],"usage":{"input_tokens":11,"output_tokens":5}}`
			if strings.Contains(string(data), "fail-test") {
				status = 401
				answer = `{"error":{"message":"private-key-claude"}}`
			}
		default:
			t.Error("unselected model called")
		}
		return &http.Response{StatusCode: status, Status: fmt.Sprint(status), Body: io.NopCloser(strings.NewReader(answer)), Header: http.Header{"Content-Type": {kind}}}, nil
	})
	cfg := host.View(ctx).Config
	cfg.Mode, cfg.URL, cfg.NodeKey = "node", server.URL, issue("node", "host")
	cfg.Cloud = []CloudShare{
		{Model: mesh.Model{ID: "api/test", Cloud: true, Tools: true}, Clients: []Grant{{ID: "alice", Monthly: 100}}},
		{Model: mesh.Model{ID: "claude/demo", Cloud: true}, Clients: []Grant{{ID: "bob", Monthly: 200}}},
	}
	if err = host.Test(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err = host.Save(cfg); err != nil {
		t.Fatal(err)
	}
	client := func(id string) *Manager {
		m := cloudManager(t, t.TempDir())
		c := m.View(ctx).Config
		c.Mode, c.URL, c.ClientKey = "client", server.URL, issue("client", id)
		if err := m.Save(c); err != nil {
			t.Fatal(err)
		}
		return m
	}
	alice, bob := client("alice"), client("bob")
	for {
		ns, err := alice.Nodes(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(ns) > 0 && ns[0].Online {
			if len(ns[0].Models) != 1 || !ns[0].Models[0].Cloud || ns[0].Models[0].ID != "api/test" {
				t.Fatalf("catalog: %v", ns)
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	models, err := bob.Models(ctx)
	if err != nil || len(models) != 1 || models[0] != "host/claude/demo" {
		t.Fatalf("bob: %v %v", models, err)
	}
	raw, _ := json.Marshal(bob.View(ctx))
	if strings.Contains(string(raw), "private-key-") || strings.Contains(string(raw), "alice") || strings.Contains(string(raw), "ag_client_") {
		t.Fatal("leaked credential or ACL")
	}
	msg := []core.Message{{Role: "user", Content: "hello"}}
	if _, err = bob.Chat(ctx, "Network/host/api/test", msg); err == nil {
		t.Fatal("guessed model was accepted")
	}
	if _, err = alice.Chat(ctx, "Network/host/api/unlisted", msg); err == nil || calls.Load() != 0 {
		t.Fatal("unselected model called")
	}
	if s, e := alice.Chat(ctx, "Network/host/api/test", msg); e != nil || s != "streamed" {
		t.Fatalf("stream: %q %v", s, e)
	}
	if _, e := alice.Chat(ctx, "Network/host/api/test", msg); e == nil || calls.Load() != 1 {
		t.Fatal("quota bypassed")
	}
	if s, e := bob.Chat(ctx, "Network/host/claude/demo", msg); e != nil || s != "claude reply" {
		t.Fatalf("claude: %q %v", s, e)
	}
	if _, e := bob.Chat(ctx, "Network/host/claude/demo", []core.Message{{Role: "user", Content: "fail-test"}}); e == nil || strings.Contains(e.Error(), "private-key") {
		t.Fatal("provider error not sanitized")
	}
	rows := host.View(ctx).CloudUsage
	if len(rows) != 2 || rows[0].Input != 70 || rows[0].Output != 30 || rows[0].Cost <= 0 || rows[0].Reserved != 0 || rows[1].Errors != 1 || rows[1].Output != 5 {
		t.Fatalf("bad usage %+v", rows)
	}
	cfg.Cloud = nil
	if err = host.Save(cfg); err != nil {
		t.Fatal(err)
	}
	if _, e := bob.Chat(ctx, "Network/host/claude/demo", msg); e == nil || calls.Load() != 3 {
		t.Fatal("last grant not revoked")
	}
	for _, file := range []string{"cloud-usage.json", "network.json"} {
		b, e := os.ReadFile(filepath.Join(hostDir, file))
		if e != nil || strings.Contains(string(b), "private-key-") || strings.Contains(string(b), "hello") {
			t.Fatal("unsafe storage")
		}
	}
}

func TestCloudBudgetAndPolicy(t *testing.T) {
	dir := t.TempDir()
	m := cloudManager(t, dir)
	if len(m.snapshot().Cloud) != 0 {
		t.Fatal("published by default")
	}
	for _, p := range []resolver.ProviderConfig{
		{Name: "Network", Endpoint: "https://cloud.example"},
		{Name: "sub", Auth: "chatgpt", Endpoint: "https://cloud.example"},
		{Name: "sub", Auth: "qwen", Endpoint: "https://cloud.example"},
		{Name: "lan", Endpoint: "https://192.168.10.1"},
		{Name: "loopback", Endpoint: "https://localhost"},
		{Name: "cleartext", Endpoint: "http://cloud.example"},
	} {
		if cloudProvider(p) {
			t.Errorf("accepted %v", p)
		}
	}
	if _, e := m.cloudSource("api/undeclared"); e == nil {
		t.Fatal("missing model")
	}
	p, _ := m.cloudSource("api/test")
	g := Grant{ID: "alice", Monthly: 100}
	req := mesh.Request{Model: "api/test"}
	msgs := []core.Message{{Role: "user", Content: "short"}}
	hold, e := m.reserve(req, msgs, p, g)
	if e != nil {
		t.Fatal(e)
	}
	m2 := cloudManager(t, dir)
	if _, e = m2.reserve(req, msgs, p, g); e != errQuota {
		t.Fatal("concurrent double spend")
	}
	if err := m.settle(hold, p, openai.Usage{PromptTokens: 20, CompletionTokens: 80}, false, false); err != nil {
		t.Fatal(err)
	}
	if _, e = m2.reserve(req, msgs, p, g); e != errQuota {
		t.Fatal("lost budget across restart")
	}
	if e = os.WriteFile(m.usagePath(), []byte("broken"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = m.reserve(req, msgs, p, g); e == nil {
		t.Fatal("corrupt ledger reopened quota")
	}
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer old.Close()
	c := m.View(t.Context()).Config
	c.Mode, c.URL, c.NodeKey = "node", old.URL, "ag_node_demo"
	c.Cloud = []CloudShare{{Model: mesh.Model{ID: "api/test", Cloud: true}, Clients: []Grant{g}}}
	if err := m.Test(t.Context(), c); err == nil || err.Error() != updateGateway {
		t.Fatalf("old gateway: %v", err)
	}
	c.Cloud[0].Clients = nil
	if err := m.Save(c); err == nil {
		t.Fatal("no ACL")
	}
}
