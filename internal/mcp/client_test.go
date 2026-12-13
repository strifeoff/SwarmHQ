package mcp

import (
	"context"
	"strings"
	"testing"
	"time"
)

// newFakeClient returns a client wired to the fake server, started with the extra
// environment variables given.
func newFakeClient(t *testing.T, extra map[string]string) *Client {
	t.Helper()
	return newFakeClientWithOptions(t, serverOptions(), extra)
}

// newFakeClientWithOptions returns a client for the fake server with the options
// given, which is how a test shortens one timeout without touching the others.
func newFakeClientWithOptions(t *testing.T, opts Options, extra map[string]string) *Client {
	t.Helper()
	command, args, env := fakeServerCommand()
	merged := map[string]string{}
	for _, item := range env {
		if name, value, found := strings.Cut(item, "="); found {
			merged[name] = value
		}
	}
	for name, value := range extra {
		merged[name] = value
	}
	cfg := ServerConfig{Name: "fake", Command: command, Args: args, Env: merged}
	return NewClient(cfg, opts)
}

// containsValue reports whether the list holds the value.
func containsValue(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// TestClientDoesNotStartUntilAsked checks the lazy start: a configured server
// costs nothing until something needs it.
func TestClientDoesNotStartUntilAsked(t *testing.T) {
	client := newFakeClient(t, nil)
	defer client.Close()

	if got := client.State(); got != StateStopped {
		t.Fatalf("состояние до запроса = %v, want остановлен", got)
	}
	if client.Restarts() != 0 {
		t.Fatalf("перезапусков = %d, want 0", client.Restarts())
	}
	if len(client.CachedTools()) != 0 {
		t.Fatal("инструменты не должны появляться до запроса")
	}
}

// TestClientListToolsAndCall checks the whole trip: the server is started, its
// tools are read, and a call returns what the server answered.
func TestClientListToolsAndCall(t *testing.T) {
	client := newFakeClient(t, nil)
	defer client.Close()
	ctx := context.Background()

	tools, err := client.ListTools(ctx)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	names := make([]string, 0, len(tools))
	for _, listed := range tools {
		names = append(names, listed.Name)
	}
	if !containsValue(names, "echo") {
		t.Fatalf("в списке нет echo: %v", names)
	}
	if got := client.State(); got != StateRunning {
		t.Fatalf("состояние после ListTools = %v, want запущен", got)
	}
	// The tools are remembered, so /mcp can list them without a second call.
	if len(client.CachedTools()) != len(tools) {
		t.Fatalf("кэш инструментов = %d, want %d", len(client.CachedTools()), len(tools))
	}

	result, err := client.CallTool(ctx, "echo", map[string]any{"text": "привет"})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	text, err := renderResult(result)
	if err != nil {
		t.Fatalf("renderResult: %v", err)
	}
	if text != "эхо: привет" {
		t.Fatalf("ответ = %q, want «эхо: привет»", text)
	}
	if result.IsError {
		t.Fatal("ответ помечен как ошибка")
	}
}

// TestClientCallTimeout checks that a server which never answers does not hang the
// caller forever.
func TestClientCallTimeout(t *testing.T) {
	opts := serverOptions()
	opts.CallTimeout = 300 * time.Millisecond
	client := newFakeClientWithOptions(t, opts, map[string]string{"AGENTUM_MCP_FAKE_SLOW": "30"})
	defer client.Close()

	start := time.Now()
	_, err := client.CallTool(context.Background(), "slow", map[string]any{})
	if err == nil {
		t.Fatal("ожидалась ошибка таймаута")
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("вызов длился %v, таймаут не сработал", elapsed)
	}
}

// TestClientCallHonoursContextCancellation checks that a cancelled question stops
// the call instead of waiting for the server.
func TestClientCallHonoursContextCancellation(t *testing.T) {
	client := newFakeClient(t, map[string]string{"AGENTUM_MCP_FAKE_SLOW": "30"})
	defer client.Close()
	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatalf("ListTools: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	if _, err := client.CallTool(ctx, "slow", map[string]any{}); err == nil {
		t.Fatal("ожидалась ошибка отмены")
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("вызов длился %v, отмена не сработала", elapsed)
	}
}
