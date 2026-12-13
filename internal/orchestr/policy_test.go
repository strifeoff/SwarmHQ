package orchestr

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"agentum/internal/agentlog"
	"agentum/internal/core"
	"agentum/internal/policy"
)

// infoResolver routes like fakeResolver but reports the provider identity for
// the data policy, from a map the tests can change mid-run: a provider that
// turns into a cloud one behind the back of the project must be caught by the
// policy before the next request.
type infoResolver struct {
	fakeResolver
	infos map[string]policy.ProviderInfo
}

func (r infoResolver) ProviderFor(ref string) (policy.ProviderInfo, error) {
	if info, ok := r.infos[ref]; ok {
		return info, nil
	}
	return policy.ProviderInfo{Name: ref, Endpoint: "http://127.0.0.1:1/v1", Local: true}, nil
}

// lanOnly builds the policy of a project that allows only the local provider
// "lan": the strictest reading of «локальный проект».
func lanOnly(t *testing.T) *policy.Effective {
	t.Helper()
	pol, err := (&policy.DataPolicy{Allow: []string{"lan"}, DenyCloud: true}).Resolve([]policy.ProviderInfo{
		{Name: "lan", Endpoint: "http://127.0.0.1:11434/v1", Local: true},
		{Name: "openai", Endpoint: "https://api.openai.com/v1", Local: false},
	})
	if err != nil {
		t.Fatal(err)
	}
	return pol
}

var (
	lanInfo   = policy.ProviderInfo{Name: "lan", Endpoint: "http://127.0.0.1:11434/v1", Local: true}
	cloudInfo = policy.ProviderInfo{Name: "openai", Endpoint: "https://api.openai.com/v1", Local: false}
)

// TestProjectPolicyRefusesCloudSlotAtStart checks that a project whose slot
// names a forbidden provider does not start, and the refusal is in the journal.
func TestProjectPolicyRefusesCloudSlotAtStart(t *testing.T) {
	prov := &fakeProvider{replies: [][]core.StreamEvent{textEvents("ок")}}
	journal := agentlog.NewJournal(0)
	_, err := NewProject(Options{
		Slots: []SlotSpec{{Role: "worker", Model: "openai/gpt", BudgetTokens: 100}},
		Provider: infoResolver{
			fakeResolver: fakeResolver{"openai/gpt": prov},
			infos:        map[string]policy.ProviderInfo{"openai/gpt": cloudInfo},
		},
		Policy:  lanOnly(t),
		Journal: journal,
	})
	if err == nil || !strings.Contains(err.Error(), "openai") {
		t.Fatalf("NewProject = %v, want a refusal naming the provider", err)
	}
	if prov.calls != 0 {
		t.Errorf("the provider served %d requests, want 0", prov.calls)
	}
	events := journal.Snapshot()
	if journalFinder(events, "worker", agentlog.KindPolicyDenied, "tool_or_provider", "openai") < 0 {
		t.Error("the journal misses the policy_denied event")
	}
	if journalFinder(events, "project", agentlog.KindPolicyProjectStart, "", "") < 0 {
		t.Error("the journal misses the policy_project_start event")
	}
}

// TestProjectPolicyDeniedBeforeRequest is the main promise of the policy: a
// local project never sends data to a cloud provider, even when the provider
// only turns into one after the project started. The request is refused and
// the fake provider sees nothing.
func TestProjectPolicyDeniedBeforeRequest(t *testing.T) {
	prov := &fakeProvider{replies: [][]core.StreamEvent{textEvents("ок")}}
	infos := map[string]policy.ProviderInfo{"lan/main": lanInfo}
	journal := agentlog.NewJournal(0)
	project, err := NewProject(Options{
		Slots:    []SlotSpec{{Role: "worker", Model: "lan/main", BudgetTokens: 1000}},
		Provider: infoResolver{fakeResolver: fakeResolver{"lan/main": prov}, infos: infos},
		Policy:   lanOnly(t),
		Journal:  journal,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Shutdown()

	// The provider behind the reference becomes a cloud one.
	infos["lan/main"] = cloudInfo

	task, err := project.Spawn("worker", "привет", "cli")
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, task)
	if task.State() != StateFailed || !strings.Contains(task.Err().Error(), "политика данных") {
		t.Fatalf("task = %q, %v, want the policy refusal", task.State(), task.Err())
	}
	if prov.calls != 0 {
		t.Errorf("the cloud provider served %d requests, want 0", prov.calls)
	}
	if journalFinder(journal.Snapshot(), "worker", agentlog.KindPolicyDenied, "tool_or_provider", "openai") < 0 {
		t.Error("the journal misses the policy_denied event")
	}
}

// TestSlotSetModelFollowsPolicy checks the model switch of a slot: a forbidden
// provider is refused with an event, an allowed one switches the slot.
func TestSlotSetModelFollowsPolicy(t *testing.T) {
	prov := &fakeProvider{replies: [][]core.StreamEvent{textEvents("ок")}}
	project, err := NewProject(Options{
		Slots: []SlotSpec{{Role: OrchestratorRole, Model: "lan/main", BudgetTokens: 1000}},
		Provider: infoResolver{
			fakeResolver: fakeResolver{"lan/main": prov, "lan/other": prov, "openai/gpt": prov},
			infos:        map[string]policy.ProviderInfo{"openai/gpt": cloudInfo},
		},
		Policy: lanOnly(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Shutdown()
	slot, _ := project.Slot(OrchestratorRole)

	if err := slot.SetModel("openai/gpt"); err == nil {
		t.Error("SetModel accepted a forbidden provider")
	}
	if slot.Model() != "lan/main" {
		t.Errorf("the model changed although the policy refused: %q", slot.Model())
	}
	if err := slot.SetModel("lan/other"); err != nil {
		t.Errorf("SetModel refused an allowed provider: %v", err)
	}
	if slot.Model() != "lan/other" {
		t.Errorf("the model did not switch: %q", slot.Model())
	}
	info, allowed := slot.PolicyInfo()
	if !allowed || !info.Local {
		t.Errorf("PolicyInfo = %+v, %v, want an allowed local provider", info, allowed)
	}
}

// TestSpawnTaskPolicyCannotWiden checks the inheritance rule: a worker gets
// the policy of the project and cannot extend it through spawn_task.
func TestSpawnTaskPolicyCannotWiden(t *testing.T) {
	prov := &fakeProvider{replies: [][]core.StreamEvent{textEvents("итог")}}
	project, err := NewProject(Options{
		Slots: []SlotSpec{
			{Role: OrchestratorRole, Model: "lan/main", BudgetTokens: 1000},
			{Role: "worker", Model: "lan/work", BudgetTokens: 1000},
		},
		Provider: infoResolver{
			fakeResolver: fakeResolver{"lan/main": prov, "lan/work": prov},
			infos:        map[string]policy.ProviderInfo{"openai/anything": cloudInfo},
		},
		Policy: lanOnly(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Shutdown()
	ctx := context.Background()
	spawn := spawnTaskTool{project}

	if _, err := spawn.Run(ctx, json.RawMessage(`{"role":"worker","prompt":"п","policy":{"allow":["openai"]}}`)); err == nil || !strings.Contains(err.Error(), "openai") {
		t.Errorf("spawn_task with a widened policy = %v, want a refusal naming openai", err)
	}
	if _, err := spawn.Run(ctx, json.RawMessage(`{"role":"worker","prompt":"п","policy":{"allow_internet_tools":true}}`)); err == nil || !strings.Contains(err.Error(), "интернет-инструменты") {
		t.Errorf("spawn_task widening internet tools = %v, want a refusal", err)
	}
	if _, err := spawn.Run(ctx, json.RawMessage(`{"role":"worker","prompt":"п","policy":{"allow":["nosuch"]}}`)); err == nil {
		t.Error("spawn_task accepted a policy naming an unknown provider")
	}
	if _, err := spawn.Run(ctx, json.RawMessage(`{"role":"worker","prompt":"п","policy":{"allow":["lan"]}}`)); err != nil {
		t.Errorf("spawn_task with a narrowing policy = %v, want it accepted", err)
	}
	if _, err := spawn.Run(ctx, json.RawMessage(`{"role":"worker","prompt":"п","policy":"не политика"}`)); err == nil {
		t.Error("spawn_task accepted a broken policy argument")
	}
	if journalFinder(project.Journal().Snapshot(), "worker", agentlog.KindPolicyDenied, "tool_or_provider", "spawn_task") < 0 {
		t.Error("the journal misses the policy_denied event of the delegation")
	}
}

// browserTool is a pool tool that can reach the internet; it counts the calls
// it was asked to run, so a test can prove the refusal happens first.
type browserTool struct {
	mu    sync.Mutex
	calls int
}

func (b *browserTool) Name() string        { return "browser" }
func (b *browserTool) Description() string { return "открыть страницу" }
func (b *browserTool) Parameters() map[string]any {
	return map[string]any{"type": "object"}
}

// Internet marks the tool as one that can open a network connection.
func (b *browserTool) Internet() bool { return true }

func (b *browserTool) Run(context.Context, json.RawMessage) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	return "страница открыта", nil
}

func (b *browserTool) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls
}

// TestInternetToolRefusedBeforeNetwork checks that a tool which can reach the
// internet is refused before it touches the network when the policy of the
// project closes that door.
func TestInternetToolRefusedBeforeNetwork(t *testing.T) {
	browser := &browserTool{}
	pool := core.NewToolRegistry()
	if err := pool.Register(browser); err != nil {
		t.Fatal(err)
	}
	prov := &fakeProvider{replies: [][]core.StreamEvent{
		toolCallReply("b1", "browser", `{"url":"https://example.com"}`),
		textEvents("готово"),
	}}
	journal := agentlog.NewJournal(0)
	project, err := NewProject(Options{
		Slots:    []SlotSpec{{Role: "worker", Model: "lan/main", BudgetTokens: 1000, Tools: []string{"browser"}}},
		Provider: infoResolver{fakeResolver: fakeResolver{"lan/main": prov}, infos: map[string]policy.ProviderInfo{}},
		Policy:   lanOnly(t),
		Pool:     pool,
		Journal:  journal,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Shutdown()

	task, err := project.Spawn("worker", "открой страницу", "cli")
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, task)
	if task.State() != StateDone {
		t.Fatalf("task = %q, %v", task.State(), task.Err())
	}
	if browser.count() != 0 {
		t.Errorf("the browser tool ran %d times, want 0", browser.count())
	}
	if journalFinder(journal.Snapshot(), "worker", agentlog.KindPolicyDenied, "tool_or_provider", "browser") < 0 {
		t.Error("the journal misses the policy_denied event of the tool")
	}
}

// TestCollectResultChecksPolicy checks that the result of a worker passes the
// same policy checks as any other answer: when the provider of the worker is
// forbidden by the time the result is collected, the result does not travel.
func TestCollectResultChecksPolicy(t *testing.T) {
	prov := &fakeProvider{replies: [][]core.StreamEvent{textEvents("итог")}}
	infos := map[string]policy.ProviderInfo{"work": lanInfo}
	project, err := NewProject(Options{
		Slots: []SlotSpec{
			{Role: OrchestratorRole, Model: "lan/main", BudgetTokens: 1000},
			{Role: "worker", Model: "work", BudgetTokens: 1000},
		},
		Provider: infoResolver{
			fakeResolver: fakeResolver{"lan/main": prov, "work": prov},
			infos:        infos,
		},
		Policy: lanOnly(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Shutdown()

	task, err := project.Spawn("worker", "сделай", "cli")
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, task)
	if task.State() != StateDone {
		t.Fatalf("worker task = %q, %v", task.State(), task.Err())
	}

	// The worker turns into a cloud one; its collected result must not pass.
	infos["work"] = cloudInfo
	collect := collectResultTool{project}
	if _, err := collect.Run(context.Background(), json.RawMessage(`{"taskID":"t1"}`)); err == nil || !strings.Contains(err.Error(), "политика данных") {
		t.Errorf("collect_result = %v, want the policy refusal", err)
	}
	if journalFinder(project.Journal().Snapshot(), "worker", agentlog.KindPolicyDenied, "tool_or_provider", "openai") < 0 {
		t.Error("the journal misses the policy_denied event of the collection")
	}
}
