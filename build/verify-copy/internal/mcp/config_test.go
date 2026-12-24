package mcp

import (
	"context"
	"strings"
	"testing"

	"agentum/internal/core"
)

// TestParseServersNoSection checks the default: a settings file without the
// section means no servers, and nothing is connected.
func TestParseServersNoSection(t *testing.T) {
	servers, err := ParseServers([]byte(`{"endpoint":"http://127.0.0.1:1/v1","model":"x"}`))
	if err != nil {
		t.Fatalf("ParseServers: %v", err)
	}
	if len(servers) != 0 {
		t.Fatalf("серверов = %d, want 0", len(servers))
	}
	pool := NewPool(servers, Options{})
	if !pool.Empty() {
		t.Fatal("пул не должен быть пустым")
	}
	if pool.Len() != 0 {
		t.Fatalf("Len = %d, want 0", pool.Len())
	}
	// Closing and registering on an empty pool is harmless.
	if err := pool.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	registry := core.NewToolRegistry()
	if err := pool.Tools(context.Background(), registry); err != nil {
		t.Fatalf("Tools: %v", err)
	}
	if registry.Len() != 0 {
		t.Fatalf("инструментов = %d, want 0", registry.Len())
	}
	if len(pool.Status()) != 0 {
		t.Fatal("статус пустого пула не пуст")
	}
}

// TestParseServersReadsSection checks the configured shape and that a broken
// entry is reported with the name of the server it belongs to.
func TestParseServersReadsSection(t *testing.T) {
	data := []byte(`{
	  "mcpServers": {
	    "zeta": {"command": "zeta-server", "args": ["--x"], "env": {"A": "1"}},
	    "alpha": {"command": "alpha-server"}
	  }
	}`)
	servers, err := ParseServers(data)
	if err != nil {
		t.Fatalf("ParseServers: %v", err)
	}
	if len(servers) != 2 {
		t.Fatalf("серверов = %d, want 2", len(servers))
	}
	// The order is by name, so registration is reproducible.
	if servers[0].Name != "alpha" || servers[1].Name != "zeta" {
		t.Fatalf("порядок = %q, %q", servers[0].Name, servers[1].Name)
	}
	if servers[1].Command != "zeta-server" || len(servers[1].Args) != 1 {
		t.Fatalf("конфигурация = %+v", servers[1])
	}
	if servers[1].Env["A"] != "1" {
		t.Fatalf("окружение = %v", servers[1].Env)
	}

	broken := []byte(`{"mcpServers":{"пустой":{"args":[]}}}`)
	if _, err := ParseServers(broken); err == nil {
		t.Fatal("ожидалась ошибка для сервера без command")
	} else if !strings.Contains(err.Error(), "пустой") {
		t.Fatalf("в ошибке нет имени сервера: %v", err)
	}
	// A command with a space inside is not one program.
	if _, err := ParseServers([]byte(`{"mcpServers":{"x":{"command":"a b"}}}`)); err == nil {
		t.Fatal("ожидалась ошибка для команды с пробелом")
	}
	// A name with a space in it is not one variable name.
	if _, err := ParseServers([]byte(`{"mcpServers":{"x":{"command":"y","env":{"bad name":"1"}}}}`)); err == nil {
		t.Fatal("ожидалась ошибка для имени переменной с пробелом")
	}
	// An empty name is not a variable name either.
	if _, err := ParseServers([]byte(`{"mcpServers":{"x":{"command":"y","env":{"":"1"}}}}`)); err == nil {
		t.Fatal("ожидалась ошибка для пустого имени переменной")
	}
	if _, err := ParseServers([]byte(`{not json`)); err == nil {
		t.Fatal("ожидалась ошибка разбора")
	}
}

// TestEnvironmentIsStable checks that the rendered environment is sorted, so a
// restart does not change it.
func TestEnvironmentIsStable(t *testing.T) {
	cfg := ServerConfig{Name: "x", Command: "y", Env: map[string]string{"B": "2", "A": "1"}}
	want := []string{"A=1", "B=2"}
	got := cfg.Environment()
	if len(got) != len(want) {
		t.Fatalf("окружение = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("окружение = %v, want %v", got, want)
		}
	}
	if empty := (ServerConfig{Command: "y"}).Environment(); empty != nil {
		t.Fatalf("пустое окружение = %v, want nil", empty)
	}
}

// TestStateString checks the wording /mcp prints.
func TestStateString(t *testing.T) {
	cases := map[State]string{StateStopped: "остановлен", StateRunning: "запущен", StateFailed: "упал"}
	for state, want := range cases {
		if got := state.String(); got != want {
			t.Fatalf("состояние %d = %q, want %q", state, got, want)
		}
	}
}
