package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"agentum/internal/core"
)

// fakePoolConfig returns the configuration of the fake server, so a test can wire
// it under any name it likes.
func fakePoolConfig(t *testing.T, name string) ServerConfig {
	t.Helper()
	command, args, env := fakeServerCommand()
	merged := map[string]string{}
	for _, item := range env {
		if key, value, found := strings.Cut(item, "="); found {
			merged[key] = value
		}
	}
	return ServerConfig{Name: name, Command: command, Args: args, Env: merged}
}

// TestPoolRegistersTools checks that the tools of a real server end up in a
// registry under their mcp_ names and can be called through it.
func TestPoolRegistersTools(t *testing.T) {
	pool := NewPool([]ServerConfig{fakePoolConfig(t, "fake")}, serverOptions())
	defer pool.Close()

	registry := core.NewToolRegistry()
	if err := pool.Tools(context.Background(), registry); err != nil {
		t.Fatalf("Tools: %v", err)
	}
	if registry.Len() == 0 {
		t.Fatal("реестр пуст")
	}
	names := registry.Names()
	if !containsValue(names, "mcp_fake_echo") {
		t.Fatalf("в реестре нет mcp_fake_echo: %v", names)
	}
	// Every name is one the registry accepts, and the specs are complete.
	specs := registry.Specs()
	if len(specs) != registry.Len() {
		t.Fatalf("спецификаций = %d, инструментов = %d", len(specs), registry.Len())
	}
	for _, spec := range specs {
		if spec.Function.Parameters == nil || spec.Function.Parameters["type"] != "object" {
			t.Fatalf("у %q нет схемы: %v", spec.Function.Name, spec.Function.Parameters)
		}
	}

	// The tool is callable through the registry, which is how the session uses it.
	out, err := registry.Run(context.Background(), core.ToolCall{
		Name:      "mcp_fake_echo",
		Arguments: json.RawMessage(`{"text":"через пул"}`),
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "эхо: через пул" {
		t.Fatalf("результат = %q", out)
	}
}

// TestPoolReportsBrokenServer checks that one server that cannot start does not
// take the tools of the others away: the failure is reported, the rest works.
func TestPoolReportsBrokenServer(t *testing.T) {
	pool := NewPool([]ServerConfig{
		{Name: "сломанный", Command: "agentum-нет-такого"},
		fakePoolConfig(t, "rabochiy"),
	}, serverOptions())
	defer pool.Close()

	registry := core.NewToolRegistry()
	err := pool.Tools(context.Background(), registry)
	if err == nil {
		t.Fatal("ожидалась ошибка про сломанный сервер")
	}
	if !strings.Contains(err.Error(), "сломанный") {
		t.Fatalf("в ошибке нет имени сервера: %v", err)
	}
	// The healthy server still contributed its tools.
	if !containsValue(registry.Names(), "mcp_rabochiy_echo") {
		t.Fatalf("инструменты рабочего сервера потеряны: %v", registry.Names())
	}
}

// TestPoolStatus checks what /mcp shows: one line per server with its state and
// its tools.
func TestPoolStatus(t *testing.T) {
	pool := NewPool([]ServerConfig{
		fakePoolConfig(t, "rabochiy"),
		fakePoolConfig(t, "спящий"),
	}, serverOptions())
	defer pool.Close()

	// Before anything is asked for, nothing is running.
	before := pool.Status()
	if len(before) != 2 {
		t.Fatalf("записей = %d, want 2", len(before))
	}
	for _, status := range before {
		if status.State != StateStopped {
			t.Fatalf("%s: состояние %v до запроса", status.Name, status.State)
		}
		if status.Started {
			t.Fatalf("%s: помечен запущенным до запроса", status.Name)
		}
	}

	if err := pool.Tools(context.Background(), core.NewToolRegistry()); err != nil {
		t.Fatalf("Tools: %v", err)
	}
	for _, status := range pool.Status() {
		if status.Name != "rabochiy" {
			continue
		}
		if !status.Started || status.State != StateRunning {
			t.Fatalf("rabochiy: состояние %v", status.State)
		}
		if !containsValue(status.Tools, "mcp_rabochiy_echo") {
			t.Fatalf("инструменты = %v", status.Tools)
		}
	}
}

// TestPoolToolNames checks the stable listing used by the interface.
func TestPoolToolNames(t *testing.T) {
	pool := NewPool([]ServerConfig{fakePoolConfig(t, "fake")}, serverOptions())
	defer pool.Close()
	if err := pool.Tools(context.Background(), nil); err != nil {
		t.Fatalf("Tools: %v", err)
	}
	names := pool.ToolNames()
	if len(names) == 0 {
		t.Fatal("имена пусты")
	}
	for i := 1; i < len(names); i++ {
		if names[i-1] > names[i] {
			t.Fatalf("имена не отсортированы: %v", names)
		}
	}
	if _, ok := pool.Tool("mcp_fake_echo"); !ok {
		t.Fatal("инструмент не найден по имени")
	}
	if _, ok := pool.Tool("нет-такого"); ok {
		t.Fatal("лишний инструмент найден")
	}
}

// TestNilPoolBehavesLikeEmpty checks that a project without MCP servers can hold
// a nil pool without special cases.
func TestNilPoolBehavesLikeEmpty(t *testing.T) {
	var pool *Pool
	if !pool.Empty() || pool.Len() != 0 || pool.ToolNames() != nil {
		t.Fatal("nil-пул должен вести себя как пустой")
	}
	if len(pool.Status()) != 0 || len(pool.Servers()) != 0 {
		t.Fatal("nil-пул не пуст")
	}
	if err := pool.Close(); err != nil {
		t.Fatalf("Close у nil: %v", err)
	}
	if _, ok := pool.Tool("x"); ok {
		t.Fatal("Tool у nil не должен находить инструмент")
	}
	if err := pool.Tools(context.Background(), core.NewToolRegistry()); err != nil {
		t.Fatalf("Tools у nil: %v", err)
	}
}

// TestPoolRejectsNameClash checks that two servers offering the same cleaned-up
// name are reported instead of silently overwriting each other. The names differ
// only in a character that is not allowed, so after cleaning they are equal.
func TestPoolRejectsNameClash(t *testing.T) {
	// "a.b" and "a_b" both clean to "a_b", so their tools would collide.
	pool := NewPool([]ServerConfig{
		fakePoolConfig(t, "a.b"),
		fakePoolConfig(t, "a_b"),
	}, serverOptions())
	defer pool.Close()

	err := pool.Tools(context.Background(), core.NewToolRegistry())
	if err == nil {
		t.Fatal("ожидалась ошибка о повторяющемся имени")
	}
	if !strings.Contains(err.Error(), "повторяется") {
		t.Fatalf("сообщение = %v", err)
	}
}

// TestToolNameTransliterates checks that a server named in Russian keeps a name
// that says something, instead of collapsing into underscores.
func TestToolNameTransliterates(t *testing.T) {
	got := ToolName("файлы", "читать")
	if got != "mcp_fajly_chitat" {
		t.Fatalf("имя = %q, want mcp_fajly_chitat", got)
	}
	if !namePattern.MatchString(got) {
		t.Fatalf("имя %q не проходит шаблон", got)
	}
	// Two Russian names must not collapse into one.
	if ToolName("файлы", "x") == ToolName("поиск", "x") {
		t.Fatal("разные серверы дают одно имя")
	}
	// A name made only of characters that cannot be kept still works.
	if got := ToolName("…", "…"); !namePattern.MatchString(got) {
		t.Fatalf("имя %q не проходит шаблон", got)
	}
}
