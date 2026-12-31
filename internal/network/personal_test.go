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

	"agentum/internal/chatgptauth"
	"agentum/internal/core"
	"agentum/internal/gateway"
	"agentum/internal/mesh"
	"agentum/internal/providers"
	"agentum/internal/providers/openai"
	"agentum/internal/providers/resolver"
)

func TestPersonalStreaming(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	dir := t.TempDir()
	t.Setenv("USERPROFILE", dir)
	t.Setenv("HOME", dir)
	keys, err := gateway.Open(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(keys.Close)
	issue := func(kind, id string) string {
		key, e := keys.Change(gateway.Principal{Kind: kind, ID: id, Group: "home"}, false)
		if e != nil {
			t.Fatal(e)
		}
		return key
	}
	server := httptest.NewServer(gateway.New(keys).Handler())
	t.Cleanup(server.Close)
	settings, err := resolver.ParseSettings([]byte(`{"providers":[{"name":"ChatGPT","auth":"chatgpt","models":["demo","extra"]},{"name":"Custom","auth":"chatgpt","endpoint":"https://fake.invalid","models":["demo"]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	auth, err := chatgptauth.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := providers.NewRegistry(settings, providers.WithChatGPTAuth(auth))
	if err != nil {
		t.Fatal(err)
	}
	host := New(dir, settings, reg, nil)
	host.claude = nil // Isolate this ChatGPT-only fixture from the installed CLI.
	t.Cleanup(host.Close)
	cfg := host.View(ctx).Config
	cfg.Mode, cfg.URL, cfg.NodeKey = "node", server.URL, issue("node", "pc1")
	grant := func(model, id string) CloudShare {
		return CloudShare{Model: mesh.Model{ID: model, Cloud: true, Tools: true}, Clients: []Grant{{ID: id}}, Personal: true}
	}
	const model = "ChatGPT/demo"
	const ref = "Network/pc1/" + model
	rule := grant(model, "pc2")
	cfg.Cloud = []CloudShare{rule}
	if _, e := host.prepare(cfg); e == nil {
		t.Fatal("enabled without login")
	}
	login := func(id string) {
		if e := auth.Set(chatgptauth.Tokens{AccountID: id, AccessToken: "secret-token", Email: "email@example.invalid"}); e != nil {
			t.Fatal(e)
		}
	}
	login("owner-1")
	v := host.View(ctx)
	if len(v.CloudModels) != 0 || len(v.PersonalModels) != 2 || len(v.Config.Cloud) != 0 {
		t.Fatal("incorrect initial catalog")
	}
	generic := rule
	generic.Personal = false
	many := rule
	many.Clients = []Grant{{ID: "pc2"}, {ID: "pc3"}}
	for _, bad := range [][]CloudShare{{generic}, {many}, {rule, grant("ChatGPT/extra", "pc3")}, {grant("Custom/demo", "pc2")}, {grant("ChatGPT/unknown", "pc2")}} {
		c := cfg
		c.Cloud = bad
		if _, e := host.prepare(c); e == nil {
			t.Fatal("invalid personal grant accepted")
		}
	}
	var count atomic.Int32
	first := make(chan struct{})
	host.cloudTransport = fakeAPI(func(r *http.Request) (*http.Response, error) {
		count.Add(1)
		data, _ := io.ReadAll(r.Body)
		var body struct {
			Model  string
			Stream bool
		}
		if r.Header.Get("Authorization") != "Bearer secret-token" || r.URL.String() != resolver.ChatGPTBackendURL+"/responses" || json.Unmarshal(data, &body) != nil || body.Model != "demo" || !body.Stream || strings.Contains(string(data), "ag_client_") {
			t.Error("wrong request")
		}
		if !strings.Contains(string(data), "read_file") {
			t.Error("tool lost on way to ChatGPT")
		}
		rd, wr := io.Pipe()
		go func() {
			defer wr.Close()
			fmt.Fprint(wr, "data: "+`{"type":"response.output_text.delta","delta":"one"}`+"\n\n")
			select {
			case <-first:
			case <-ctx.Done():
				return
			}
			fmt.Fprint(wr, "data: "+`{"type":"response.output_item.added","item":{"type":"function_call","id":"fc1","call_id":"call_1","name":"read_file"}}`+"\n\ndata: "+`{"type":"response.function_call_arguments.delta","item_id":"fc1","delta":"{\"path\":\"index.js\"}"}`+"\n\n")
			fmt.Fprint(wr, "data: "+`{"type":"response.output_text.delta","delta":"two"}`+"\n\ndata: "+`{"type":"response.completed","response":{"usage":{"input_tokens":11,"output_tokens":2}}}`+"\n\n")
		}()
		return &http.Response{StatusCode: 200, Body: rd, Header: http.Header{"Content-Type": {"text/event-stream"}}}, nil
	})
	if err = host.Save(cfg); err != nil {
		t.Fatal(err)
	}
	client := func(id string) *Manager {
		m := cloudManager(t, t.TempDir())
		c := m.View(ctx).Config
		c.Mode, c.URL, c.ClientKey = "client", server.URL, issue("client", id)
		if e := m.Save(c); e != nil {
			t.Fatal(e)
		}
		return m
	}
	pc2, pc3 := client("pc2"), client("pc3")
	for {
		models, e := pc2.Models(ctx)
		if e != nil {
			t.Fatal(e)
		}
		if len(models) == 1 && models[0] == "pc1/"+model {
			nodes, e := pc2.Nodes(ctx)
			if e != nil || len(nodes) != 1 || len(nodes[0].Models) != 1 || nodes[0].Models[0].Specialty != "agentum-chatgpt" {
				t.Fatal("missing ChatGPT marker", e)
			}
			break
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(20 * time.Millisecond)
	}
	msg := []core.Message{{Role: "user", Content: "hello"}}
	if _, e := pc3.Chat(ctx, ref, msg); e == nil || count.Load() != 0 {
		t.Fatal("another client authorized")
	}
	if _, e := pc2.Chat(ctx, "Network/pc1/ChatGPT/extra", msg); e == nil || count.Load() != 0 {
		t.Fatal("unselected model called")
	}
	var text, toolName, toolArgs string
	tools := []core.ToolSpec{{Type: "function", Function: core.FunctionSpec{Name: "read_file", Description: "Read a project file", Parameters: map[string]any{"type": "object", "properties": map[string]any{"path": map[string]string{"type": "string"}}}}}}
	err = pc2.ChatStream(ctx, ref, msg, tools, func(ev core.StreamEvent) error {
		if ev.Kind == core.EventToolCall {
			toolName += ev.Name
			toolArgs += ev.Arguments
		}
		if ev.Text == "one" && text == "" {
			close(first)
		}
		text += ev.Text
		return nil
	})
	if err != nil || text != "onetwo" || count.Load() != 1 {
		t.Fatalf("stream: %q %v", text, err)
	}
	if toolName != "read_file" || toolArgs != `{"path":"index.js"}` {
		t.Fatal("missing tool call", toolName, toolArgs)
	}
	rows := host.View(ctx).CloudUsage
	if len(rows) != 1 || rows[0].Input != 11 || rows[0].Output != 2 || rows[0].Cost != 0 {
		t.Fatalf("usage %v", rows)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "network.json"))
	for _, v := range []State{host.View(ctx), pc2.View(ctx), pc3.View(ctx)} {
		b, _ := json.Marshal(v)
		raw = append(raw, b...)
	}
	for _, secret := range []string{"secret-token", "owner-1", "email@example.invalid"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("leaked credential")
		}
	}
	_, bound, e := host.personalSource(model)
	if e != nil {
		t.Fatal(e)
	}
	login("owner-2")
	if e = bound.Generate(ctx, "demo", msg, nil, openai.Sampling{}, func(core.StreamEvent) error { return nil }, nil); e == nil || count.Load() != 1 {
		t.Fatal("account changed after dispatch")
	}
	if err = host.Save(host.View(ctx).Config); err != nil {
		t.Fatal(err)
	}
	if offers, e := host.offers(cfg.Cloud); e == nil || len(offers) != 0 {
		t.Fatal("new account auto-authorized")
	}
	login("owner-1")
	if offers, e := host.offers(cfg.Cloud); e != nil || len(offers) != 1 {
		t.Fatal("owner not restored")
	}
	if err = auth.Logout(); err != nil {
		t.Fatal(err)
	}
	if offers, e := host.offers(cfg.Cloud); e == nil || len(offers) != 0 {
		t.Fatal("logout did not suspend")
	}
	cfg.Cloud = nil
	if err = host.Save(cfg); err != nil {
		t.Fatal(err)
	}
	login("owner-1")
	if _, _, e := host.personalSource(model); e == nil {
		t.Fatal("revocation lost")
	}
}
