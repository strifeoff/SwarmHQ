package orchestr

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"agentum/internal/core"
	"agentum/internal/mesh"
	"agentum/internal/policy"
)

type testCatalog struct{ rules Routing }

type toolCatalog struct{ testCatalog }

func (toolCatalog) Nodes(context.Context) ([]mesh.Node, error) {
	return []mesh.Node{{ID: "pc1", Models: []mesh.Model{{ID: "ClaudeCode/sonnet", Tools: true}}}}, nil
}

func TestPersonalCLIChatRoutingTools(t *testing.T) {
	s := &Slot{role: OrchestratorRole, proj: &Project{network: &testCatalog{Routing{Enabled: true}}}}
	messages := []core.Message{{Role: "system", Content: "chat"}}
	tools := []core.ToolSpec{{}}
	tools[0].Function.Name = "list_nodes"
	out, offered := s.routeRequest(t.Context(), "Network/pc1/ClaudeCode/sonnet", messages, tools)
	if len(offered) != 0 || len(out) != 1 || out[0].Content != "chat" {
		t.Fatal("CLI received routing instructions or tools")
	}
	s.proj.network = &toolCatalog{testCatalog{Routing{Enabled: true}}}
	out, offered = s.routeRequest(t.Context(), "Network/pc1/ClaudeCode/sonnet", messages, tools)
	if len(offered) != 1 || !strings.Contains(out[0].Content, "list_nodes") {
		t.Fatal("enabled CLI missing routing tools")
	}
	out, offered = s.routeRequest(t.Context(), "Network/pc1/ChatGPT/m", messages, tools)
	if len(offered) != 1 || !strings.Contains(out[0].Content, "list_nodes") {
		t.Fatal("routing lost on other models")
	}
}

func (n *testCatalog) Rules() Routing                           { return n.rules }
func (*testCatalog) Nodes(context.Context) ([]mesh.Node, error) { return nil, nil }
func (*testCatalog) LocalModels() []string                      { return []string{"local/m"} }

func TestExplicitReassignmentAndIsolation(t *testing.T) {
	ctx := t.Context()
	catalog := &testCatalog{Routing{Enabled: true, Max: 1, AutoModel: true, AutoNode: true, Reassign: true, Pins: map[string]bool{"tester": true}}}
	bad := &fakeProvider{errs: []error{errors.New("node offline")}}
	good := &fakeProvider{replies: [][]core.StreamEvent{{{Kind: core.EventText, Text: "ok"}}}}
	local := &fakeProvider{}
	r := fakeResolver{"local/m": local, "Network/a/L/m": bad, "Network/b/L/m": good}
	p, err := NewProject(Options{Provider: r, Network: catalog, Slots: []SlotSpec{{Role: OrchestratorRole, Main: true, Model: "local/m", BudgetTokens: 10000}, {Role: "tester", Model: "local/m", BudgetTokens: 10000}}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Shutdown()
	s, _ := p.Slot("tester")
	s.RestoreHistory([]core.Message{{Role: "user", Content: "private history"}})
	delegate := func() (*Task, error) { return p.delegate(ctx, "tester", "verify", "a", "L/m", nil) }
	if _, err = delegate(); err == nil {
		t.Fatal("bypassed pin")
	}
	catalog.rules.Pins = nil
	catalog.rules.AutoNode = false
	if _, err = delegate(); err == nil {
		t.Fatal("bypassed automatic selection switch")
	}
	catalog.rules.AutoNode = true
	task, err := delegate()
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, task)
	if task.State() != StateFailed || len(good.requests()) != 0 || len(local.requests()) != 0 {
		t.Fatal("unexpected automatic fallback")
	}
	tool := catalogTool{p, "reassign_task"}
	args := json.RawMessage(`{"taskID":"t1","node":"b","model":"L/m"}`)
	if _, err = tool.Run(ctx, args); err != nil {
		t.Fatal(err)
	}
	next, err := p.Task("t2")
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, next)
	if next.Result() != "ok" || next.Model != "Network/b/L/m" || s.Model() != "local/m" {
		t.Fatal("wrong destination or role overwritten", next.Model, next.Err(), next.Result())
	}
	if _, err = tool.Run(ctx, args); err == nil {
		t.Fatal("replayed reassignment")
	}
	msgs := good.requests()[0]
	if len(msgs) != 1 || msgs[0].Content != "verify" {
		t.Fatal("history crossed providers", msgs)
	}
}

func TestRoutingPolicyAndCancellation(t *testing.T) {
	catalog := &testCatalog{Routing{Enabled: true, Max: 1, AutoModel: true, AutoNode: true, Parallel: true}}
	blocked := &fakeProvider{gate: make(chan struct{})}
	r := fakeResolver{"local/m": blocked, "Network/b/L/m": blocked}
	opts := Options{Provider: r, Network: catalog, Slots: []SlotSpec{{Role: OrchestratorRole, Main: true, Model: "local/m", BudgetTokens: 10000}, {Role: "tester", Model: "local/m", BudgetTokens: 10000}}}
	opts.Policy = policy.Default([]policy.ProviderInfo{{Name: "Network"}})
	strict, err := NewProject(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer strict.Shutdown()
	if strict.rules().Enabled {
		t.Fatal("strict project permits network")
	}
	if _, err = strict.delegate(t.Context(), "tester", "x", "b", "L/m", nil); err == nil {
		t.Fatal("policy bypass")
	}
	opts.Policy = nil
	p, err := NewProject(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Shutdown()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first, err := p.delegate(ctx, "tester", "x", "b", "L/m", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.delegate(ctx, "tester", "y", "b", "L/m", nil); err == nil || !strings.Contains(err.Error(), "предел") {
		t.Fatal("limit not enforced", err)
	}
	cancel()
	waitDone(t, first)
	if first.State() != StateCancelled {
		t.Fatal(first.State(), first.Err())
	}
}
