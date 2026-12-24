package builtin

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"agentum/internal/core"
	"agentum/internal/workspace"
)

// TestEchoTool checks the demo tool the CLI and the web interface register
// under -demo-tools: it repeats its argument and refuses malformed input.
func TestEchoTool(t *testing.T) {
	tool := NewEcho()
	if tool.Name() != "echo" || tool.Description() == "" {
		t.Errorf("echo = %q, %q", tool.Name(), tool.Description())
	}
	schema, ok := tool.Parameters()["properties"].(map[string]any)
	if !ok || schema["text"] == nil {
		t.Errorf("Parameters() = %v", tool.Parameters())
	}
	out, err := call(t, tool, `{"text":"привет"}`)
	if err != nil || out != "привет" {
		t.Errorf("Run() = %q, %v", out, err)
	}
	for _, args := range []string{`{`, `{"text":5}`, `{"other":"x"}`, `[]`} {
		if out, err := call(t, tool, args); err == nil {
			t.Errorf("Run(%s) = %q, want an error", args, out)
		}
	}
	if _, err := tool.Run(context.Background(), nil); err == nil {
		t.Error("Run(nil) accepted missing arguments")
	}
	if _, err := call(t, tool, `{}`); err == nil || !strings.Contains(err.Error(), "text") {
		t.Errorf("Run({}) error = %v, want a missing argument message", err)
	}
}

// TestEchoRegisters checks that the demo tool fits next to the workspace tools
// in one registry.
func TestEchoRegisters(t *testing.T) {
	registry := core.NewToolRegistry()
	if err := registry.Register(NewEcho()); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(NewEcho()); err == nil {
		t.Error("registered the echo tool twice")
	}
	if got := registry.Names(); len(got) != 1 || got[0] != "echo" {
		t.Errorf("Names() = %v", got)
	}
}

// newWS creates a workspace over a fresh temporary directory.
func newWS(t *testing.T) *workspace.LocalFS {
	t.Helper()
	fs, err := workspace.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

// call runs a tool with JSON arguments.
func call(t *testing.T, tool core.Tool, args string) (string, error) {
	t.Helper()
	return tool.Run(context.Background(), json.RawMessage(args))
}

func TestNewTools(t *testing.T) {
	tools := NewTools(newWS(t), nil)
	want := []string{"read_file", "write_file", "edit_file", "list_dir", "search", "find_file", "run_command", "git", "run_background", "command_output", "command_stop"}
	if len(tools) != len(want) {
		t.Fatalf("NewTools() returned %d tools, want %d", len(tools), len(want))
	}
	for i, tool := range tools {
		if tool.Name() != want[i] {
			t.Errorf("tools[%d].Name() = %q, want %q", i, tool.Name(), want[i])
		}
		if tool.Description() == "" {
			t.Errorf("%s has no description", tool.Name())
		}
		if params := tool.Parameters(); params["type"] != "object" {
			t.Errorf("%s parameters = %+v", tool.Name(), params)
		}
	}
	// Every tool must satisfy the core contract and register without conflict.
	registry := core.NewToolRegistry()
	for _, tool := range tools {
		if err := registry.Register(tool); err != nil {
			t.Fatal(err)
		}
	}
	if registry.Len() != len(want) {
		t.Errorf("registry holds %d tools", registry.Len())
	}
}
