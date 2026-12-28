package network

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentum/internal/core"
	"agentum/internal/gateway"
	"agentum/internal/mcp"
	"agentum/internal/mesh"
	protocol "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// Serve a real local stdio tool in the child process. The model is simulated.
func TestClaudeClientMCP(t *testing.T) {
	if os.Getenv("AGENTUM_TEST_CLAUDE_MCP") != "1" {
		t.Skip("child process")
	}
	srv := server.NewMCPServer("demo", "1.0", server.WithToolCapabilities(false))
	srv.AddTool(protocol.NewTool("ping", protocol.WithString("value", protocol.Required())), func(_ context.Context, req protocol.CallToolRequest) (*protocol.CallToolResult, error) {
		value, err := req.RequireString("value")
		if err != nil || value != "hello" {
			return protocol.NewToolResultError("unexpected arguments"), nil
		}
		return protocol.NewToolResultText("pong"), nil
	})
	if err := server.ServeStdio(srv); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeToolParser(t *testing.T) {
	for _, bad := range []string{
		`{"name":"run_command","arguments":{}}`,
		`{"name":"mcp_demo_ping","arguments":[]}`,
		`{"name":"mcp_demo_ping","arguments":{},"name":"mcp_demo_ping"}`,
		`{"name":"mcp_demo_ping","arguments":{}} trailing`,
		`{"name":"mcp_demo_ping","arguments":{"unfinished"`,
	} {
		b := claudeBridge{marker: "CALL_demo", tools: []core.ToolSpec{{Type: "function", Function: core.FunctionSpec{Name: "mcp_demo_ping"}}}, emit: func(core.StreamEvent) error { t.Fatal("leaked invalid call"); return nil }}
		for _, frag := range []string{" C", "ALL_", "demo\r\n", bad} {
			if err := b.receive(core.StreamEvent{Kind: core.EventText, Text: frag}); err != nil {
				t.Fatal(err)
			}
		}
		if b.finish() == nil {
			t.Error("accepted", bad)
		}
	}
}

func TestClaudeOwnerStream(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	keys, err := gateway.Open(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(keys.Close)
	server := httptest.NewServer(gateway.New(keys).Handler())
	t.Cleanup(server.Close)
	issue := func(kind, id string) string {
		key, e := keys.Change(gateway.Principal{Kind: kind, ID: id, Group: "home"}, false)
		if e != nil {
			t.Fatal(e)
		}
		return key
	}
	dir := t.TempDir()
	host := cloudManager(t, dir)
	var switched, paid atomic.Bool
	var requests atomic.Int32
	host.claude = &claudeCLI{run: func(ctx context.Context, args []string, input []byte, consume func(io.Reader) error) error {
		if strings.Join(args, " ") == "auth status" {
			method := "claude.ai"
			if paid.Load() {
				method = "api_key"
			}
			return consume(strings.NewReader(fmt.Sprintf(`{"loggedIn":true,"authMethod":%q,"email":"owner%t@example.invalid"}`, method, switched.Load())))
		}
		requests.Add(1)
		arguments := strings.Join(args, " ")
		for _, required := range []string{"--model sonnet", "--tools  ", "--strict-mcp-config", "--restricted", "--disable-slash-commands", "--no-session-persistence", "--include-partial-messages", "--disallowedTools mcp__*"} {
			if !strings.Contains(arguments, required) {
				t.Error("missing", required)
			}
		}
		if strings.Contains(arguments, "hello") || !strings.Contains(string(input), "hello") || !json.Valid(input) {
			t.Error("invalid CLI input")
		}
		if len(input) > 0 && input[0] == '{' {
			var req struct {
				Marker   string `json:"call_marker"`
				Messages []core.Message
				Tools    []core.ToolSpec
			}
			if err := json.Unmarshal(input, &req); err != nil || len(req.Tools) != 1 || req.Marker == "" || req.Tools[0].Function.Name != "mcp_demo_ping" {
				return fmt.Errorf("missing tool contract")
			}
			last := req.Messages[len(req.Messages)-1]
			if last.Role == "user" {
				text := req.Marker + "\n" + `{"name":"mcp_demo_ping","arguments":{"value":"hello"}}`
				return consume(strings.NewReader(fmt.Sprintf(`{"type":"result","subtype":"success","result":%q}`, text)))
			}
			calls := req.Messages[len(req.Messages)-2].ToolCalls
			if last.Role != "tool" || last.Content != "pong" || len(calls) != 1 || last.ToolCallID == "" || calls[0].ID != last.ToolCallID {
				return fmt.Errorf("missing tool result")
			}
		}
		return consume(strings.NewReader(`{"type":"system","email":"private"}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"private"}}}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"one"}}}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"two"}}}
{"type":"result","subtype":"success","result":"onetwo","usage":{"input_tokens":11,"output_tokens":2,"cache_read_input_tokens":3}}
`))
	}}
	cfg := host.View(ctx).Config
	cfg.Mode, cfg.URL, cfg.NodeKey = "node", server.URL, issue("node", "pc1")
	cfg.Cloud = []CloudShare{{Personal: true, Model: mesh.Model{ID: "ClaudeCode/sonnet", Cloud: true}, Clients: []Grant{{ID: "pc2"}}}}
	paid.Store(true)
	if _, err = host.prepare(cfg); err == nil {
		t.Fatal("API key accepted as subscription")
	}
	paid.Store(false)
	cfg.Cloud[0].Model.Tools = true
	cfg.Cloud[0].Model.Vision = true
	if _, err = host.prepare(cfg); err == nil {
		t.Fatal("vision advertised")
	}
	cfg.Cloud[0].Model.Vision = false
	if err = host.Save(cfg); err != nil {
		t.Fatal(err)
	}
	client := cloudManager(t, t.TempDir())
	c := client.View(ctx).Config
	c.Mode, c.URL, c.ClientKey = "client", server.URL, issue("client", "pc2")
	if err = client.Save(c); err != nil {
		t.Fatal(err)
	}
	for {
		models, e := client.Models(ctx)
		if e != nil {
			t.Fatal(e)
		}
		if len(models) == 1 && models[0] == "pc1/ClaudeCode/sonnet" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	const ref = "Network/pc1/ClaudeCode/sonnet"
	msg := []core.Message{{Role: "user", Content: "hello"}}
	result, err := client.Chat(ctx, ref, msg)
	if err != nil || result != "onetwo" {
		t.Fatal(result, err)
	}
	rows := host.View(ctx).CloudUsage
	if len(rows) != 1 || rows[0].Input != 14 || rows[0].Output != 2 || rows[0].Cost != 0 {
		t.Fatal(rows)
	}
	raw, e := os.ReadFile(filepath.Join(dir, "network.json"))
	if e != nil || strings.Contains(string(raw), "@example.invalid") {
		t.Fatal("identity leak")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pool := mcp.NewPool([]mcp.ServerConfig{{Name: "demo", Command: exe, Args: []string{"-test.run=^TestClaudeClientMCP$"}, Env: map[string]string{"AGENTUM_TEST_CLAUDE_MCP": "1"}}}, mcp.Options{})
	defer pool.Close()
	registry := core.NewToolRegistry()
	if err := pool.Tools(ctx, registry); err != nil {
		t.Fatal(err)
	}
	result, err = core.NewSession(client, ref).SetTools(registry).Run(ctx, "hello")
	if err != nil || result != "onetwo" || requests.Load() != 3 {
		t.Fatal(result, err, requests.Load())
	}
	switched.Store(true)
	if _, err = client.Chat(ctx, ref, msg); err == nil || requests.Load() != 3 {
		t.Fatal("account change failed open")
	}
}

func TestClaudeIncomplete(t *testing.T) {
	for _, s := range []string{"", `{"type":"result","subtype":"error","result":"private"}`, `{"type":"assistant"}`, `{"type":"result","subtype":"success","is_error":true,"result":"private"}`} {
		if err := claudeStream(strings.NewReader(s), func(core.StreamEvent) error { t.Fatal("unexpected output"); return nil }, nil); err == nil {
			t.Fatal("missing error")
		}
	}
}
