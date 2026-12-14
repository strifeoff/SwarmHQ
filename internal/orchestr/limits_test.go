package orchestr

import (
	"errors"
	"testing"

	"agentum/internal/core"
	"agentum/internal/providers/openai"
)

type sizedProvider struct{ *fakeProvider }

func (s sizedProvider) ContextSize(id string) int {
	if id == "model" {
		return 16384
	}
	return 0
}

func TestUnlimitedAfter212288(t *testing.T) {
	limits := core.DefaultRoleLimits()
	prov := &fakeProvider{replies: [][]core.StreamEvent{textEvents("one"), textEvents("two"), textEvents("three")}, usage: []openai.Usage{{PromptTokens: 212280, CompletionTokens: 8}, {PromptTokens: 21, CompletionTokens: 4}}}
	specs := []SlotSpec{{Role: "Кодер", Model: "model", Limits: &limits}}
	p, err := NewProject(Options{Provider: fakeResolver{"model": sizedProvider{prov}}, Slots: specs})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Shutdown()
	s, _ := p.Slot("Кодер")
	run := func() *Task {
		task, err := p.Spawn("Кодер", "go", "chat")
		if err != nil {
			t.Fatal(err)
		}
		waitDone(t, task)
		return task
	}
	if a := run(); a.Err() != nil || s.Spent() != 212288 || s.Budget() != 0 {
		t.Fatal(a.Err(), s.Spent(), s.Budget())
	}
	if b := run(); b.Result() != "two" || s.Spent() != 212313 {
		t.Fatal(b.Err(), s.Spent())
	}
	c := s.Counters()
	if c.ContextUsed != 25 || c.TaskSpent != 25 || c.ContextLimit != 16384 || c.ContextSource != "server" {
		t.Fatalf("counters %+v", c)
	}
	changed := limits
	changed.Unlimited = false
	changed.SessionTokens = 210000
	changed.AutoContext = false
	changed.ContextSize = 500000
	specs[0].Limits = &changed
	if err = p.SetRoles(specs); err != nil {
		t.Fatal(err)
	}
	if a := run(); !errors.Is(a.Err(), ErrBudgetExceeded) || s.Counters().ContextLimit != 500000 || prov.calls != 2 {
		t.Fatal(a.Err(), s.Counters())
	}
	specs[0].Limits = &limits
	if err = p.SetRoles(specs); err != nil {
		t.Fatal(err)
	}
	if a := run(); a.Result() != "three" || s.Spent() < 212313 {
		t.Fatal(a.Err(), s.Spent())
	}
}

func TestTaskBudgetRestartsEachTask(t *testing.T) {
	limits := core.DefaultRoleLimits()
	limits.Unlimited = false
	limits.TaskTokens = 10
	prov := &fakeProvider{replies: [][]core.StreamEvent{toolCallReply("c", "missing", "{}"), textEvents("next")}, usage: []openai.Usage{{PromptTokens: 11, CompletionTokens: 4}}}
	p, err := NewProject(Options{Provider: fakeResolver{"m": prov}, Slots: []SlotSpec{{Role: "tester", Model: "m", Limits: &limits}}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Shutdown()
	a, _ := p.Spawn("tester", "one", "chat")
	waitDone(t, a)
	if !errors.Is(a.Err(), ErrBudgetExceeded) || prov.calls != 1 {
		t.Fatal(a.Err())
	}
	b, _ := p.Spawn("tester", "two", "chat")
	waitDone(t, b)
	if b.Result() != "next" {
		t.Fatal(b.Err())
	}
}

func TestNetworkRoleToolsAreOptIn(t *testing.T) {
	network := &testCatalog{rules: Routing{Enabled: true, Max: 1}}
	write := &recordingWrite{}
	pool := core.NewToolRegistry()
	if err := pool.Register(write); err != nil {
		t.Fatal(err)
	}
	const ref = "Network/pc1/local/m"
	prov := &fakeProvider{replies: [][]core.StreamEvent{toolCallReply("call", "write_file", `{"path":"private"}`), toolCallReply("call", "write_file", `{"path":"allowed"}`), textEvents("done")}}
	p, err := NewProject(Options{Network: network, Provider: fakeResolver{ref: prov}, Pool: pool, Slots: []SlotSpec{{Role: "tester", Model: ref, Tools: []string{"write_file"}, BudgetTokens: 5000}}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Shutdown()
	a, _ := p.Spawn("tester", "one", "chat")
	waitDone(t, a)
	if a.Err() == nil || len(write.paths) > 0 {
		t.Fatal("unapproved tool executed")
	}
	network.rules.RoleTools = true
	b, _ := p.Spawn("tester", "two", "chat")
	waitDone(t, b)
	if b.Err() != nil || len(write.paths) != 1 || write.paths[0] != "allowed" {
		t.Fatal(b.Err(), write.paths)
	}
}
