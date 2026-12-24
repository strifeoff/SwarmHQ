package network_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentum/internal/core"
	"agentum/internal/gateway"
	"agentum/internal/mesh"
	"agentum/internal/network"
	"agentum/internal/orchestr"
	"agentum/internal/providers"
	"agentum/internal/providers/resolver"
)

func newManager(t *testing.T, endpoint string) *network.Manager {
	t.Helper()
	s, err := resolver.ParseSettings([]byte(fmt.Sprintf(`{"providers":[{"name":"Strata","endpoint":"%s/v1","models":["lead","worker"]}]}`, endpoint)))
	if err != nil {
		t.Fatal(err)
	}
	r, err := providers.NewRegistry(s)
	if err != nil {
		t.Fatal(err)
	}
	m := network.New(t.TempDir(), s, r, nil)
	t.Cleanup(m.Close)
	return m
}

func TestTwoNodesAndForeman(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var workerCalls, steps atomic.Int32
	first := make(chan struct{})
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"id":"lead"},{"id":"worker"}]}`)
			return
		}
		var req mesh.Request
		if r.Header.Get("Authorization") != "" || r.URL.Path != "/v1/chat/completions" || json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Errorf("unexpected local request %s", r.URL.Path)
			w.WriteHeader(400)
			return
		}
		last := string(req.Messages[len(req.Messages)-1].Content)
		if req.Model == "worker" {
			workerCalls.Add(1)
			if last == `"stream"` {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"first"}}]}`+"\n\n")
				w.(http.Flusher).Flush()
				select {
				case <-first:
				case <-r.Context().Done():
					return
				case <-ctx.Done():
					return
				}
				fmt.Fprint(w, `data: {"choices":[{"delta":{"content":" second"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
				return
			}
			if last != `"do work"` {
				t.Errorf("wrong delegation %s", last)
			}
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"worker reply"},"finish_reason":"stop"}]}`)
			return
		}
		if req.Model != "lead" {
			t.Errorf("unknown model %q", req.Model)
			w.WriteHeader(400)
			return
		}
		step := steps.Add(1)
		call := func(name, args string) {
			if !slices.ContainsFunc(req.Tools, func(x core.ToolSpec) bool { return x.Function.Name == name }) {
				t.Errorf("%s missing", name)
			}
			fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"call%d","type":"function","function":{"name":%q,"arguments":%q}}]},"finish_reason":"tool_calls"}]}`, step, name, args)
		}
		switch step {
		case 1:
			call("list_models", "{}")
		case 2:
			if !strings.Contains(last, "pc2") {
				t.Errorf("catalog missing node: %s", last)
			}
			call("spawn_task", `{"role":"worker1","node":"pc2","model":"Strata/worker","prompt":"do work"}`)
		case 3:
			if !strings.Contains(last, "t2") {
				t.Errorf("spawn failed: %s", last)
			}
			call("collect_result", `{"taskID":"t2"}`)
		default:
			if !strings.Contains(last, "worker reply") {
				t.Errorf("result missing: %s", last)
			}
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"final answer"},"finish_reason":"stop"}]}`)
		}
	}))
	t.Cleanup(local.Close)
	s, err := gateway.Open(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	key := func(group, kind, id string) string {
		v, err := s.Change(gateway.Principal{Group: group, Kind: kind, ID: id}, false)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	g := gateway.New(s)
	g.Foreman = "pc1/Strata/lead"
	gw := httptest.NewServer(g.Handler())
	t.Cleanup(gw.Close)
	c := network.Config{URL: gw.URL, Mode: "node", Device: "node", Limit: 2, Routing: orchestr.Routing{Enabled: true, Parallel: true, AutoNode: true, AutoModel: true, Reassign: true, Max: 4, Preference: "баланс"}}
	var host *network.Manager
	for id, model := range map[string]string{"pc1": "lead", "pc2": "worker"} {
		n := newManager(t, local.URL)
		c.NodeKey = key("lab", "node", id)
		c.ShareMetrics = id == "pc2"
		c.Shares = []mesh.Model{{ID: "Strata/" + model, Tools: true}}
		if err = n.Test(ctx, c); err != nil {
			t.Fatal(err)
		}
		if err = n.Save(c); err != nil {
			t.Fatal(err)
		}
		if id == "pc2" {
			host = n
		}
	}
	m := newManager(t, local.URL)
	c.Mode = "client"
	c.ClientKey = c.NodeKey
	c.NodeKey = ""
	c.Shares = nil
	if m.Test(ctx, c) == nil {
		t.Fatal("client accepted node key")
	}
	c.ClientKey = key("lab", "client", "alice")
	if err = m.Save(c); err != nil {
		t.Fatal(err)
	}
	for {
		ids, e := m.Models(ctx)
		if e != nil {
			t.Fatal(e)
		}
		if slices.Contains(ids, "orchestrator") && slices.Contains(ids, "pc2/Strata/worker") {
			break
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(20 * time.Millisecond)
	}
	nodes, err := m.Nodes(ctx)
	if err != nil || len(nodes) != 2 {
		t.Fatal("expected two registered workers", err)
	}
	for _, worker := range nodes {
		if worker.Protocol != 1 || (worker.Resources != nil) != (worker.ID == "pc2") {
			t.Fatalf("unexpected metrics sharing for %s", worker.ID)
		}
		if worker.Resources != nil && (worker.Resources.CPU == 0 || !worker.Resources.Valid()) {
			t.Fatal("invalid advertised resources")
		}
	}
	view, _ := json.Marshal(m.View(ctx))
	if strings.Contains(string(view), c.ClientKey) {
		t.Fatal("credential leak in settings")
	}
	var stream strings.Builder
	err = m.ChatStreamUsage(ctx, "Network/pc2/Strata/worker", []core.Message{{Role: "user", Content: "stream"}}, nil, func(e core.StreamEvent) error {
		stream.WriteString(e.Text)
		if e.Text == "first" {
			close(first)
		}
		return nil
	}, nil)
	if err != nil || stream.String() != "first second" {
		t.Fatalf("stream %q %v", stream.String(), err)
	}
	ask := []core.Message{{Role: "user", Content: "delegate"}}
	var acc core.Accumulator
	err = m.ChatStreamUsage(ctx, "Network/orchestrator", ask, nil, acc.Add, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := acc.Message()
	if err != nil || got.Content != "final answer" || steps.Load() != 4 || workerCalls.Load() != 2 {
		t.Fatalf("orchestration: %v %v", got, err)
	}
	if m.ChatStreamUsage(ctx, "Network/pc1/Strata/worker", ask, nil, acc.Add, nil) == nil {
		t.Fatal("model silently routed to another node")
	}
	other := newManager(t, local.URL)
	c.ClientKey = key("other", "client", "alice")
	if err = other.Save(c); err != nil {
		t.Fatal(err)
	}
	if ns, e := other.Nodes(ctx); e != nil || len(ns) != 0 {
		t.Fatal("cross-group nodes", ns, e)
	}
	host.Close()
	if m.ChatStreamUsage(ctx, "Network/pc2/Strata/worker", ask, nil, acc.Add, nil) == nil {
		t.Fatal("offline node received work")
	}
	if _, err = s.Change(gateway.Principal{Group: "lab", Kind: "client", ID: "alice"}, true); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Nodes(ctx); err == nil {
		t.Fatal("revoked client accepted")
	}
}

func TestRejectMisplacedKeysBeforeContact(t *testing.T) {
	var contacted atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contacted.Store(true)
	}))
	defer server.Close()
	m := newManager(t, server.URL)
	cfg := m.View(t.Context()).Config
	cfg.Mode, cfg.URL = "client", server.URL
	for _, wrong := range []string{"sk-strata-example", "ag_node_example"} {
		cfg.ClientKey = wrong
		if m.Test(t.Context(), cfg) == nil || m.Save(cfg) == nil {
			t.Fatal("wrong client key accepted")
		}
	}
	cfg.Mode, cfg.NodeKey = "node", "ag_client_example"
	cfg.Shares = []mesh.Model{{ID: "Strata/worker"}}
	if m.Test(t.Context(), cfg) == nil || m.Save(cfg) == nil || contacted.Load() {
		t.Fatal("wrong credentials accepted or forwarded")
	}
}

func TestRejectUnsafeConfiguration(t *testing.T) {
	m := newManager(t, "https://outside.invalid")
	if m.Rules().Enabled || m.View(t.Context()).Config.Mode != "local" {
		t.Fatal("network must be opt-in")
	}
	cfg := network.Config{URL: "http://outside.invalid", Mode: "client", ClientKey: "ag_client_test", Routing: orchestr.Routing{Max: 1, Preference: "баланс"}}
	if m.Save(cfg) == nil {
		t.Fatal("plain HTTP outside loopback")
	}
	cfg.URL = "https://gateway.invalid"
	cfg.Mode = "node"
	cfg.Device = "PC"
	cfg.Limit = 1
	cfg.NodeKey = "ag_node_test"
	cfg.Shares = []mesh.Model{{ID: "Strata/worker"}}
	if m.Save(cfg) == nil {
		t.Fatal("shared external provider")
	}
	var req mesh.Request
	if err := json.Unmarshal([]byte(`{"model":"x","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://outside.invalid/image"}}]}]}`), &req); err != nil {
		t.Fatal(err)
	}
	if _, err := req.Decode(); err == nil {
		t.Fatal("external image URL")
	}
}
