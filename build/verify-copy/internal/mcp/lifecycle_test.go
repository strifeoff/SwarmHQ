package mcp

import (
	"context"
	"os"
	"strings"
	"testing"
)

// TestClientServerErrorResult checks that an error the server reports is kept as
// an error, so the model can read it as a failure.
func TestClientServerErrorResult(t *testing.T) {
	client := newFakeClient(t, nil)
	defer client.Close()

	result, err := client.CallTool(context.Background(), "boom", map[string]any{})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if result == nil || !result.IsError {
		t.Fatal("ожидался результат с признаком ошибки")
	}
	text, err := renderResult(result)
	if err != nil {
		t.Fatalf("renderResult: %v", err)
	}
	if text != "намеренная ошибка" {
		t.Fatalf("текст ошибки = %q", text)
	}
}

// TestClientPassesEnvironment checks that the configured variables reach the
// subprocess, which is how a server is given its token or its path.
func TestClientPassesEnvironment(t *testing.T) {
	client := newFakeClient(t, map[string]string{"AGENTUM_MCP_FAKE_TOKEN": "секрет"})
	defer client.Close()

	result, err := client.CallTool(context.Background(), "env", map[string]any{"name": "AGENTUM_MCP_FAKE_TOKEN"})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	text, err := renderResult(result)
	if err != nil {
		t.Fatalf("renderResult: %v", err)
	}
	if text != "секрет" {
		t.Fatalf("значение = %q, want «секрет»", text)
	}
}

// TestClientMissingCommand checks the message a server that cannot be started
// produces: it must name the server and say what went wrong.
func TestClientMissingCommand(t *testing.T) {
	client := NewClient(ServerConfig{
		Name:    "нет-такого",
		Command: "agentum-нет-такого-сервера",
	}, serverOptions())
	defer client.Close()

	_, err := client.ListTools(context.Background())
	if err == nil {
		t.Fatal("ожидалась ошибка запуска")
	}
	if !strings.Contains(err.Error(), "нет-такого") {
		t.Fatalf("в ошибке нет имени сервера: %v", err)
	}
}

// TestClientCloseStopsProcess checks that a closed client leaves no process behind
// and refuses to start again.
func TestClientCloseStopsProcess(t *testing.T) {
	client := newFakeClient(t, nil)
	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	pid := client.processID(t)

	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if alive, _ := processAlive(pid); alive {
		t.Fatalf("процесс %d всё ещё жив после Close", pid)
	}
	// A second Close is harmless.
	if err := client.Close(); err != nil {
		t.Fatalf("повторный Close: %v", err)
	}
	if err := client.Start(context.Background()); err == nil {
		t.Fatal("после Close запуск должен быть запрещён")
	}
}

// TestClientCloseWithoutStart checks that closing a server that never ran is not
// an error.
func TestClientCloseWithoutStart(t *testing.T) {
	client := newFakeClient(t, nil)
	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// TestClientCrashOnStart checks a server that dies before the handshake: the
// client reports it instead of hanging.
func TestClientCrashOnStart(t *testing.T) {
	client := newFakeClient(t, map[string]string{"AGENTUM_MCP_FAKE_MODE": "crash-on-start"})
	defer client.Close()

	if _, err := client.ListTools(context.Background()); err == nil {
		t.Fatal("ожидалась ошибка запуска")
	}
}

// processID returns the identifier of the running subprocess.
func (c *Client) processID(t *testing.T) int {
	t.Helper()
	pid, ok := c.currentPID()
	if !ok {
		t.Fatal("у клиента нет процесса")
	}
	return pid
}

// currentPID reports the identifier of the running subprocess, and whether there
// is one. The watcher may replace the process at any moment, so a test that looks
// for a change has to tolerate the gap.
func (c *Client) currentPID() (int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cmd == nil || c.cmd.Process == nil {
		return 0, false
	}
	return c.cmd.Process.Pid, true
}

// processAlive reports whether the process is still running. The client usually
// waits for its own process, so signal zero is enough to ask.
func processAlive(pid int) (bool, error) {
	process, err := os.FindProcess(pid)
	if err != nil {
		return false, err
	}
	return process.Signal(osSignalZero) == nil, nil
}
