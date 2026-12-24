package slottools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentum/internal/core"
	"agentum/internal/orchestr"
	"agentum/internal/tools/builtin"
	"agentum/internal/workspace"
	sshfs "agentum/internal/workspace/ssh"
)

// localPool builds the tools of the run workspace over a fresh directory.
func localPool(t *testing.T) *core.ToolRegistry {
	t.Helper()
	dir := t.TempDir()
	ws, err := workspace.NewLocalFS(dir)
	if err != nil {
		t.Fatal(err)
	}
	registry := core.NewToolRegistry()
	for _, tool := range builtinTools(ws) {
		if err := registry.Register(tool); err != nil {
			t.Fatal(err)
		}
	}
	return registry
}

func builtinTools(ws workspace.Workspace) []core.Tool {
	return builtin.NewTools(ws, func(string) (bool, error) { return true, nil })
}

// spec returns a slot specification with one workspace.
func spec(workspace orchestr.WorkspaceSpec, tools ...string) orchestr.SlotSpec {
	return orchestr.SlotSpec{Role: "worker", Model: "m", BudgetTokens: 10, Workspace: workspace, Tools: tools}
}

func TestBuildSharesThePoolForTheRunWorkspace(t *testing.T) {
	pool := localPool(t)
	b := New(Options{Pool: pool})
	got, err := b.build(spec(orchestr.WorkspaceSpec{Type: orchestr.WorkspaceLocal}))
	if err != nil {
		t.Fatal(err)
	}
	if got != pool {
		t.Error("a slot that names no workspace got its own tools instead of the pool")
	}
}

func TestBuildLocalWorkspace(t *testing.T) {
	dir := t.TempDir()
	b := New(Options{Pool: localPool(t), Approve: func(string) (bool, error) { return true, nil }})
	tools, err := b.build(spec(orchestr.WorkspaceSpec{Type: orchestr.WorkspaceLocal, Root: dir}, "read_file"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(tools.Names(), ","); got != "read_file" {
		t.Errorf("tools = %q, want only the named one", got)
	}

	// Without a list of tools every workspace tool is offered.
	all, err := b.build(spec(orchestr.WorkspaceSpec{Type: orchestr.WorkspaceLocal, Root: dir}))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"read_file", "write_file", "list_dir", "search", "run_command"} {
		if _, ok := all.Get(name); !ok {
			t.Errorf("the local slot has no tool %q: %v", name, all.Names())
		}
	}
	// The tools really act in the directory the slot named.
	registry := all
	tool, _ := registry.Get("write_file")
	if _, err := tool.Run(context.Background(), args(`{"path":"a.txt","content":"привет"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.txt")); err != nil {
		t.Errorf("the slot did not write into its own root: %v", err)
	}
}

func TestBuildRefusesWhatItCannotBuild(t *testing.T) {
	b := New(Options{Pool: localPool(t)})
	// A directory that does not exist.
	missing := filepath.Join(t.TempDir(), "нет")
	if _, err := b.build(spec(orchestr.WorkspaceSpec{Type: orchestr.WorkspaceLocal, Root: missing})); err == nil {
		t.Error("a local slot accepted a directory that does not exist")
	}
	// A tool the workspace does not have.
	if _, err := b.build(spec(orchestr.WorkspaceSpec{Type: orchestr.WorkspaceLocal, Root: t.TempDir()}, "нет")); err == nil {
		t.Error("the builder accepted a tool the specification invented")
	}
	// An ssh slot without a host is refused before any connection.
	sshSpec := orchestr.WorkspaceSpec{Type: orchestr.WorkspaceSSH, Host: " ", User: "u"}
	if _, err := b.build(spec(sshSpec)); err == nil {
		t.Error("an ssh slot without a host was accepted")
	}
}

func TestBuildDemoToolJoinsTheWorkspaceTools(t *testing.T) {
	b := New(Options{Demo: true, Approve: func(string) (bool, error) { return true, nil }})
	tools, err := b.build(spec(orchestr.WorkspaceSpec{Type: orchestr.WorkspaceLocal, Root: t.TempDir()}))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := tools.Get("echo"); !ok {
		t.Errorf("the demo tool is missing: %v", tools.Names())
	}
}

func TestConfigTakesTheSlotsOwnValues(t *testing.T) {
	opts := Options{SSH: sshfs.Config{ConnectTimeout: 3 * time.Second, Timeout: 7 * time.Second, SkipHostKeyCheck: true}}
	cfg, err := Config(orchestr.WorkspaceSpec{
		Type:                  orchestr.WorkspaceSSH,
		Host:                  "box:2222",
		User:                  "alice",
		KeyPath:               sshfs.AgentKeyPath,
		Root:                  "/srv/demo",
		ConnectTimeoutSeconds: 5,
	}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "box:2222" || cfg.User != "alice" || cfg.Root != "/srv/demo" || cfg.KeyPath != sshfs.AgentKeyPath {
		t.Errorf("the slot's own settings were lost: %+v", cfg)
	}
	if cfg.ConnectTimeout != 5*time.Second || cfg.Timeout != 7*time.Second {
		t.Errorf("timeouts = %v/%v, want the slot's 5s and the defaults' 7s", cfg.ConnectTimeout, cfg.Timeout)
	}
	if !cfg.SkipHostKeyCheck {
		t.Error("the shared settings were not taken over")
	}
}

func TestConfigRefusesABadSpecification(t *testing.T) {
	if _, err := Config(orchestr.WorkspaceSpec{Type: orchestr.WorkspaceSSH, Host: "box", ConnectTimeoutSeconds: -3}, Options{}); err == nil {
		t.Error("a negative connectTimeoutSeconds was accepted")
	}
	if _, err := Config(orchestr.WorkspaceSpec{Type: orchestr.WorkspaceSSH, Host: "box", KeyPath: filepath.Join(t.TempDir(), "нет")}, Options{}); err == nil {
		t.Error("a missing key file was accepted")
	}
}

// args returns the JSON arguments of one tool call.
func args(body string) json.RawMessage { return json.RawMessage(body) }
