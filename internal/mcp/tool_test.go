package mcp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"

	"agentum/internal/core"
)

// TestToolImplementsCoreTool checks that the adapter satisfies the interface the
// session uses, which is the whole point of the mapping.
func TestToolImplementsCoreTool(t *testing.T) {
	adapter := &tool{
		server: "fs",
		tool: mcp.Tool{
			Name:        "read_file",
			Description: "Прочитать файл",
			InputSchema: mcp.ToolInputSchema{
				Type:       "object",
				Properties: map[string]any{"path": map[string]any{"type": "string"}},
				Required:   []string{"path"},
			},
		},
		call: func(context.Context, string, map[string]any) (*mcp.CallToolResult, error) {
			return mcp.NewToolResultText("содержимое"), nil
		},
	}
	var asTool core.Tool = adapter
	if got := asTool.Name(); got != "mcp_fs_read_file" {
		t.Fatalf("имя = %q, want mcp_fs_read_file", got)
	}
	if asTool.Description() != "Прочитать файл" {
		t.Fatalf("описание = %q", asTool.Description())
	}
	params := asTool.Parameters()
	if params["type"] != "object" {
		t.Fatalf("тип схемы = %v, want object", params["type"])
	}
	properties, ok := params["properties"].(map[string]any)
	if !ok || properties["path"] == nil {
		t.Fatalf("схема не сохранила параметр path: %v", params)
	}
	if _, ok := params["required"]; !ok {
		t.Fatalf("схема не сохранила required: %v", params)
	}
}

// TestToolNameIsAcceptedByCore checks that the cleaned-up name passes the same
// pattern the tool registry enforces, so a server with awkward names still works.
func TestToolNameIsAcceptedByCore(t *testing.T) {
	cases := map[string]string{
		"fs":  "read_file",
		"net": "fetch.url",
		"x":   "very/long name with spaces",
	}
	for server, toolName := range cases {
		name := ToolName(server, toolName)
		if !namePattern.MatchString(name) {
			t.Fatalf("имя %q не проходит шаблон", name)
		}
	}
	// A very long name is capped, because the APIs allow 64 characters.
	long := ToolName("сервер", string(make([]byte, 200)))
	if len(long) > 64 {
		t.Fatalf("длина имени = %d, больше 64", len(long))
	}
}

// TestToolRunPassesArguments checks that the arguments reach the server as a JSON
// object and the answer comes back as text.
func TestToolRunPassesArguments(t *testing.T) {
	var gotName string
	var gotArgs map[string]any
	adapter := &tool{
		server: "demo",
		tool:   mcp.Tool{Name: "echo"},
		call: func(_ context.Context, name string, args map[string]any) (*mcp.CallToolResult, error) {
			gotName, gotArgs = name, args
			return mcp.NewToolResultText("ок"), nil
		},
	}
	out, err := adapter.Run(context.Background(), json.RawMessage(`{"text":"привет","n":1}`))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "ок" {
		t.Fatalf("результат = %q", out)
	}
	if gotName != "echo" {
		t.Fatalf("имя инструмента на сервере = %q, want echo", gotName)
	}
	if gotArgs["text"] != "привет" {
		t.Fatalf("аргументы = %v", gotArgs)
	}
}

// TestToolRunEmptyArguments checks that a tool called without arguments still
// sends an object, which is what the servers expect.
func TestToolRunEmptyArguments(t *testing.T) {
	var got map[string]any
	adapter := &tool{
		server: "demo",
		tool:   mcp.Tool{Name: "ping"},
		call: func(_ context.Context, _ string, args map[string]any) (*mcp.CallToolResult, error) {
			got = args
			return mcp.NewToolResultText("pong"), nil
		},
	}
	for _, args := range []string{"", "{}", "  "} {
		if _, err := adapter.Run(context.Background(), json.RawMessage(args)); err != nil {
			t.Fatalf("Run(%q): %v", args, err)
		}
		if got == nil {
			t.Fatalf("Run(%q): аргументы не переданы", args)
		}
	}
}

// TestToolRunServerError checks that an error the server reports becomes an error
// of the tool, so the model reads it as a failure.
func TestToolRunServerError(t *testing.T) {
	adapter := &tool{
		server: "demo",
		tool:   mcp.Tool{Name: "boom"},
		call: func(context.Context, string, map[string]any) (*mcp.CallToolResult, error) {
			return mcp.NewToolResultError("сервер отказал"), nil
		},
	}
	out, err := adapter.Run(context.Background(), json.RawMessage(`{}`))
	if err == nil {
		t.Fatalf("ожидалась ошибка, результат %q", out)
	}
	if err.Error() != "сервер отказал" {
		t.Fatalf("текст ошибки = %q", err)
	}
}

// TestToolRunClientError checks that a failing client is reported as it is.
func TestToolRunClientError(t *testing.T) {
	adapter := &tool{
		server: "demo",
		tool:   mcp.Tool{Name: "boom"},
		call: func(context.Context, string, map[string]any) (*mcp.CallToolResult, error) {
			return nil, context.DeadlineExceeded
		},
	}
	if _, err := adapter.Run(context.Background(), json.RawMessage(`{}`)); err == nil {
		t.Fatal("ожидалась ошибка клиента")
	}
}

// TestToolRunWithoutCall checks that an adapter with no client refuses the call
// instead of panicking.
func TestToolRunWithoutCall(t *testing.T) {
	adapter := &tool{server: "demo", tool: mcp.Tool{Name: "x"}}
	if _, err := adapter.Run(context.Background(), json.RawMessage(`{}`)); err == nil {
		t.Fatal("ожидалась ошибка")
	}
}

// TestToolParametersAlwaysHaveType checks that the schema always declares a type,
// because the model APIs expect one.
func TestToolParametersAlwaysHaveType(t *testing.T) {
	adapter := &tool{server: "s", tool: mcp.Tool{Name: "t"}}
	params := adapter.Parameters()
	if params["type"] != "object" {
		t.Fatalf("тип схемы = %v, want object", params["type"])
	}
	if _, ok := params["properties"]; !ok {
		t.Fatalf("в схеме нет properties: %v", params)
	}
}
