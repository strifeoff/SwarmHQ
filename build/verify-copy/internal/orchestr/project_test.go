package orchestr

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"agentum/internal/agentlog"
	"agentum/internal/core"
	"agentum/internal/policy"
	"agentum/internal/providers/openai"
)

// fakeResolver routes model references to fake providers, like the registry.
type fakeResolver map[string]core.Provider

func (r fakeResolver) Resolve(ref string) (core.Provider, string, error) {
	p, ok := r[ref]
	if !ok {
		return nil, "", errors.New("fake: unknown model " + ref)
	}
	return p, ref, nil
}

// ProviderFor reports a local provider for every known reference: the fakes of
// the interface tests never carry a data policy.
func (r fakeResolver) ProviderFor(ref string) (policy.ProviderInfo, error) {
	if _, ok := r[ref]; !ok {
		return policy.ProviderInfo{}, errors.New("fake: unknown model " + ref)
	}
	return policy.ProviderInfo{Name: ref, Endpoint: "http://127.0.0.1:1/v1", Local: true}, nil
}

func (r fakeResolver) ChatStreamUsage(ctx context.Context, ref string, messages []core.Message, tools []core.ToolSpec, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error {
	p, _, err := r.Resolve(ref)
	if err != nil {
		return err
	}
	if reporter, ok := p.(usageReporter); ok {
		return reporter.ChatStreamUsage(ctx, ref, messages, tools, onEvent, onUsage)
	}
	return p.ChatStream(ctx, ref, messages, tools, onEvent)
}

// fakeProvider scripts streamed replies and records every request. When the
// usage list is set, ChatStreamUsage reports the exact counts per call. The
// gate, when set, holds every request until it is released; started, when set,
// receives a signal for every request start.
type fakeProvider struct {
	replies [][]core.StreamEvent
	usage   []openai.Usage
	errs    []error
	gate    chan struct{}
	started chan struct{}

	mu    sync.Mutex
	seen  [][]core.Message
	calls int
}

func (p *fakeProvider) Models(context.Context) ([]string, error) { return []string{"demo"}, nil }

func (p *fakeProvider) Chat(ctx context.Context, _ string, messages []core.Message) (string, error) {
	var acc core.Accumulator
	if err := p.ChatStream(ctx, "", messages, nil, acc.Add); err != nil {
		return "", err
	}
	reply, err := acc.Message()
	if err != nil {
		return "", err
	}
	return reply.Content, nil
}

func (p *fakeProvider) ChatStream(ctx context.Context, _ string, messages []core.Message, _ []core.ToolSpec, onEvent func(core.StreamEvent) error) error {
	return p.serve(ctx, messages, onEvent, nil)
}

func (p *fakeProvider) ChatStreamUsage(ctx context.Context, _ string, messages []core.Message, _ []core.ToolSpec, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error {
	return p.serve(ctx, messages, onEvent, onUsage)
}

func (p *fakeProvider) serve(ctx context.Context, messages []core.Message, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error {
	p.mu.Lock()
	p.seen = append(p.seen, append([]core.Message(nil), messages...))
	index := p.calls
	p.calls++
	p.mu.Unlock()
	if p.started != nil {
		select {
		case p.started <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if p.gate != nil {
		select {
		case <-p.gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if index < len(p.errs) && p.errs[index] != nil {
		return p.errs[index]
	}
	if onUsage != nil && index < len(p.usage) {
		onUsage(p.usage[index])
	}
	if index >= len(p.replies) {
		return errors.New("fake: no scripted reply")
	}
	for _, ev := range p.replies[index] {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := onEvent(ev); err != nil {
			return err
		}
	}
	return nil
}

// requests returns the message list of every request, in order.
func (p *fakeProvider) requests() [][]core.Message {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([][]core.Message(nil), p.seen...)
}

// recordingWrite is a pool tool named write_file: it records the paths it was
// asked to write.
type recordingWrite struct {
	mu    sync.Mutex
	paths []string
}

func (w *recordingWrite) Name() string        { return "write_file" }
func (w *recordingWrite) Description() string { return "тестовая запись файла" }
func (w *recordingWrite) Parameters() map[string]any {
	return map[string]any{"type": "object"}
}

func (w *recordingWrite) Run(_ context.Context, args json.RawMessage) (string, error) {
	if path, ok := stringArg(args, "path"); ok {
		w.mu.Lock()
		w.paths = append(w.paths, path)
		w.mu.Unlock()
	}
	return "записано", nil
}

// waitDone waits for a task with a generous timeout, so a bug fails the test
// instead of hanging it.
func waitDone(t *testing.T, task *Task) {
	t.Helper()
	select {
	case <-task.Done():
	case <-time.After(10 * time.Second):
		t.Fatalf("task %s did not finish in time", task.ID)
	}
}

// journalFinder searches the journal events by slot, kind, and one payload
// value; it returns the index of the first match or -1.
func journalFinder(events []agentlog.Event, slot, kind, payloadKey, payloadValue string) int {
	for i, ev := range events {
		if ev.Slot != slot || ev.Kind != kind {
			continue
		}
		if payloadKey == "" || ev.Payload[payloadKey] == payloadValue {
			return i
		}
	}
	return -1
}

func textEvents(texts ...string) []core.StreamEvent {
	out := make([]core.StreamEvent, 0, len(texts)+1)
	for _, text := range texts {
		out = append(out, core.StreamEvent{Kind: core.EventText, Text: text})
	}
	return append(out, core.StreamEvent{Kind: core.EventDone, FinishReason: "stop"})
}

func toolCallReply(id, name, args string) []core.StreamEvent {
	return []core.StreamEvent{
		{Kind: core.EventToolCall, Index: 0, ID: id, Name: name, Arguments: args},
		{Kind: core.EventDone, FinishReason: "tool_calls"},
	}
}

func TestProjectDelegation(t *testing.T) {
	pool := core.NewToolRegistry()
	write := &recordingWrite{}
	if err := pool.Register(write); err != nil {
		t.Fatal(err)
	}
	longReply := strings.Repeat("x", 5000)

	orch := &fakeProvider{replies: [][]core.StreamEvent{
		toolCallReply("s1", "spawn_task", `{"role":"worker","prompt":"сделай отчёт"}`),
		toolCallReply("c1", "collect_result", `{"taskID":"t2"}`),
		textEvents("всё готово"),
	}}
	worker := &fakeProvider{replies: [][]core.StreamEvent{
		toolCallReply("w1", "write_file", `{"path":"notes.md","content":"текст"}`),
		textEvents(longReply),
	}}

	project, err := NewProject(Options{
		Slots: []SlotSpec{
			{Role: OrchestratorRole, Model: "orch", System: "делег", BudgetTokens: 10000},
			{Role: "worker", Model: "work", BudgetTokens: 10000, Tools: []string{"write_file"}},
		},
		Provider: fakeResolver{"orch": orch, "work": worker},
		Pool:     pool,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Shutdown()

	task, err := project.Spawn(OrchestratorRole, "делег", "cli")
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, task)
	if task.State() != StateDone || task.Result() != "всё готово" {
		t.Fatalf("orchestrator task = %q, %v", task.State(), task.Err())
	}

	// The file the worker wrote became an artifact of its task.
	workerTask, err := project.Task("t2")
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, workerTask)
	if workerTask.State() != StateDone || workerTask.Artifact() != "notes.md" {
		t.Errorf("worker task = %q, artifact %q", workerTask.State(), workerTask.Artifact())
	}
	if len(write.paths) != 1 || write.paths[0] != "notes.md" {
		t.Errorf("write_file saw %v", write.paths)
	}

	// The orchestrator received the worker result compressed: the 5000-rune
	// reply is clipped, and the artifact path is appended.
	third := orch.requests()[2]
	found := false
	for _, m := range third {
		if m.Role == "tool" && strings.Contains(m.Content, "артефакт: notes.md") && strings.Contains(m.Content, "…") && len(m.Content) < len(longReply) {
			found = true
		}
	}
	if !found {
		t.Errorf("orchestrator did not receive a compressed result, last request: %+v", third)
	}

	// Both slots accounted their requests.
	orchSlot, _ := project.Slot(OrchestratorRole)
	workerSlot, _ := project.Slot("worker")
	if orchSlot.Spent() <= 0 || workerSlot.Spent() <= 0 {
		t.Errorf("spent: orch %d, worker %d", orchSlot.Spent(), workerSlot.Spent())
	}

	// The journal tells the story. The strict order below holds by
	// construction: a spawn is recorded before its turn starts, the delegation
	// is recorded while spawn_task runs, and collect_result only completes
	// after the worker task settled.
	events := project.Journal().Snapshot()
	order := []struct {
		slot, kind, key, value string
	}{
		{OrchestratorRole, agentlog.KindTaskSpawned, "task", "t1"},
		{OrchestratorRole, agentlog.KindTurnStart, "task", "t1"},
		{OrchestratorRole, agentlog.KindToolCall, "tool", "spawn_task"},
		{"worker", agentlog.KindTaskSpawned, "task", "t2"},
		{"worker", agentlog.KindTurnStart, "task", "t2"},
		{"worker", agentlog.KindToolCall, "tool", "write_file"},
		{"worker", agentlog.KindToolResult, "tool", "write_file"},
		{"worker", agentlog.KindTaskDone, "task", "t2"},
		{OrchestratorRole, agentlog.KindToolResult, "tool", "collect_result"},
		{OrchestratorRole, agentlog.KindTaskDone, "task", "t1"},
	}
	last := -1
	for _, step := range order {
		index := journalFinder(events, step.slot, step.kind, step.key, step.value)
		if index < 0 {
			t.Errorf("journal misses %s %s (%s=%s)", step.slot, step.kind, step.key, step.value)
			continue
		}
		if index < last {
			t.Errorf("journal out of order at %s %s: %d before %d", step.slot, step.kind, index, last)
		}
		last = index
	}
	// Events whose position races with the other slot are checked for
	// presence only.
	for _, present := range []struct{ slot, kind, key, value string }{
		{OrchestratorRole, agentlog.KindToolResult, "tool", "spawn_task"},
		{OrchestratorRole, agentlog.KindToolCall, "tool", "collect_result"},
	} {
		if journalFinder(events, present.slot, present.kind, present.key, present.value) < 0 {
			t.Errorf("journal misses %s %s (%s=%s)", present.slot, present.kind, present.key, present.value)
		}
	}
	// tokens_used was recorded for every model request of both slots.
	tokens := 0
	for _, ev := range events {
		if ev.Kind == agentlog.KindTokensUsed {
			tokens++
		}
	}
	if tokens != 5 {
		t.Errorf("tokens_used events = %d, want 5 (3 orchestrator + 2 worker)", tokens)
	}
}

func TestProjectParallelTasks(t *testing.T) {
	gate := make(chan struct{})
	started := make(chan struct{}, 4)
	prov := &fakeProvider{gate: gate, started: started, replies: [][]core.StreamEvent{textEvents("готово"), textEvents("готово")}}
	project, err := NewProject(Options{
		Slots: []SlotSpec{
			{Role: "a", Model: "m/a", BudgetTokens: 100},
			{Role: "b", Model: "m/b", BudgetTokens: 100},
		},
		Provider: fakeResolver{"m/a": prov, "m/b": prov},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Shutdown()

	taskA, err := project.Spawn("a", "па", "cli")
	if err != nil {
		t.Fatal(err)
	}
	taskB, err := project.Spawn("b", "пб", "cli")
	if err != nil {
		t.Fatal(err)
	}
	// Both slots must reach their request while the gate is still closed:
	// this only happens when the slots run in parallel goroutines.
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("slot a did not start")
	}
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("slot b did not start")
	}
	if taskA.State() != StateRunning || taskB.State() != StateRunning {
		t.Errorf("states = %q, %q, want both running", taskA.State(), taskB.State())
	}
	close(gate)
	waitDone(t, taskA)
	waitDone(t, taskB)
	if taskA.State() != StateDone || taskB.State() != StateDone {
		t.Errorf("states = %q, %q, want both done", taskA.State(), taskB.State())
	}
	if taskA.Result() != "готово" || taskB.Result() != "готово" {
		t.Errorf("results = %q, %q", taskA.Result(), taskB.Result())
	}
}

func TestProjectCancel(t *testing.T) {
	gate := make(chan struct{}) // never released
	started := make(chan struct{}, 4)
	prov := &fakeProvider{gate: gate, started: started, replies: [][]core.StreamEvent{textEvents("не дождались")}}
	project, err := NewProject(Options{
		Slots:    []SlotSpec{{Role: "worker", Model: "m", BudgetTokens: 1000}},
		Provider: fakeResolver{"m": prov},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Shutdown()

	running, err := project.Spawn("worker", "первый", "cli")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("task did not start")
	}
	queued, err := project.Spawn("worker", "второй", "cli")
	if err != nil {
		t.Fatal(err)
	}

	if err := project.Cancel(running.ID); err != nil {
		t.Fatal(err)
	}
	waitDone(t, running)
	if running.State() != StateCancelled {
		t.Errorf("running task = %q, want cancelled", running.State())
	}
	// The queued task is cancelled too, whether it had started or not.
	if err := project.Cancel(queued.ID); err != nil {
		t.Fatal(err)
	}
	waitDone(t, queued)
	if queued.State() != StateCancelled {
		t.Errorf("queued task = %q, want cancelled", queued.State())
	}
	cancelled := 0
	for _, ev := range project.Journal().Snapshot() {
		if ev.Kind == agentlog.KindTaskCancelled {
			cancelled++
		}
	}
	if cancelled != 2 {
		t.Errorf("task_cancelled events = %d, want 2", cancelled)
	}
	// Cancelling an unknown task reports an error; cancelling a finished one
	// does nothing.
	if err := project.Cancel("t99"); err == nil {
		t.Error("accepted an unknown task")
	}
	if err := project.Cancel(running.ID); err != nil {
		t.Errorf("cancelling a finished task: %v", err)
	}
}

func TestProjectBudget(t *testing.T) {
	prov := &fakeProvider{
		replies: [][]core.StreamEvent{textEvents("один"), textEvents("два"), textEvents("три")},
		usage: []openai.Usage{
			{PromptTokens: 20, CompletionTokens: 5},
			{PromptTokens: 20, CompletionTokens: 5},
			{PromptTokens: 20, CompletionTokens: 5},
		},
	}
	project, err := NewProject(Options{
		Slots:    []SlotSpec{{Role: "worker", Model: "m", BudgetTokens: 50}},
		Provider: fakeResolver{"m": prov},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Shutdown()
	slot, _ := project.Slot("worker")

	first, _ := project.Spawn("worker", "q1", "cli")
	waitDone(t, first)
	if first.State() != StateDone || slot.Spent() != 25 {
		t.Fatalf("first task = %q, spent %d", first.State(), slot.Spent())
	}
	second, _ := project.Spawn("worker", "q2", "cli")
	waitDone(t, second)
	if second.State() != StateDone || slot.Spent() != 50 {
		t.Fatalf("second task = %q, spent %d", second.State(), slot.Spent())
	}
	// The budget is reached: the next request is refused before it leaves.
	third, _ := project.Spawn("worker", "q3", "cli")
	waitDone(t, third)
	if third.State() != StateFailed || !errors.Is(third.Err(), ErrBudgetExceeded) {
		t.Fatalf("third task = %q, %v, want the budget error", third.State(), third.Err())
	}
	if slot.Spent() != 50 || prov.calls != 2 {
		t.Errorf("spent %d, provider calls %d, want 50 and 2", slot.Spent(), prov.calls)
	}
	events := project.Journal().Snapshot()
	if journalFinder(events, "worker", agentlog.KindBudgetExceeded, "", "") < 0 {
		t.Error("journal misses the budget_exceeded event")
	}
	used := 0
	for _, ev := range events {
		if ev.Kind == agentlog.KindTokensUsed {
			used++
		}
	}
	if used != 2 {
		t.Errorf("tokens_used events = %d, want 2", used)
	}
}

func TestProjectShutdown(t *testing.T) {
	gate := make(chan struct{}) // never released
	started := make(chan struct{}, 4)
	prov := &fakeProvider{gate: gate, started: started, replies: [][]core.StreamEvent{textEvents("не дождались")}}
	project, err := NewProject(Options{
		Slots:    []SlotSpec{{Role: "worker", Model: "m", BudgetTokens: 1000}},
		Provider: fakeResolver{"m": prov},
	})
	if err != nil {
		t.Fatal(err)
	}
	running, _ := project.Spawn("worker", "первый", "cli")
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("task did not start")
	}
	queued, _ := project.Spawn("worker", "второй", "cli")

	// Shutdown cancels the project context and waits for the slot goroutines.
	project.Shutdown()
	waitDone(t, running)
	waitDone(t, queued)
	if running.State() != StateCancelled || queued.State() != StateCancelled {
		t.Errorf("states = %q, %q, want both cancelled", running.State(), queued.State())
	}
	if _, err := project.Spawn("worker", "после", "cli"); err == nil {
		t.Error("spawned a task after shutdown")
	}
}

func TestProjectValidation(t *testing.T) {
	prov := &fakeProvider{replies: [][]core.StreamEvent{textEvents("ок")}}
	resolver := fakeResolver{"m": prov}

	if _, err := NewProject(Options{Slots: []SlotSpec{{Role: "a", Model: "m", BudgetTokens: 1}}}); err == nil {
		t.Error("accepted a project without a provider")
	}
	// A project may start with no slots: the interface chat runs this way until
	// the first role is added.
	empty, err := NewProject(Options{Provider: resolver})
	if err != nil {
		t.Fatalf("an empty project was refused: %v", err)
	}
	empty.Shutdown()
	if _, err := NewProject(Options{
		Slots:    []SlotSpec{{Role: "a", Model: "nosuch", BudgetTokens: 1}},
		Provider: resolver,
	}); err == nil {
		t.Error("accepted a slot with an unknown model")
	}
	if _, err := NewProject(Options{
		Slots:    []SlotSpec{{Role: "a", Model: "m", BudgetTokens: 1, Tools: []string{"nosuch"}}},
		Provider: resolver,
	}); err == nil {
		t.Error("accepted a slot with an unknown tool")
	}

	project, err := NewProject(Options{Slots: []SlotSpec{{Role: "worker", Model: "m", BudgetTokens: 10}}, Provider: resolver})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Shutdown()
	if _, err := project.Spawn("nosuch", "задача", "cli"); err == nil {
		t.Error("spawned into an unknown slot")
	}
	if _, err := project.Spawn("worker", "   ", "cli"); err == nil {
		t.Error("spawned an empty prompt")
	}
	if _, err := project.Task("t99"); err == nil {
		t.Error("found an unknown task")
	}
	// The orchestrator role is optional; a project without one simply has no
	// orchestrator.
	if project.Orchestrator() != nil {
		t.Error("reported an orchestrator for a project without one")
	}
}

func TestTaskTools(t *testing.T) {
	gate := make(chan struct{})
	started := make(chan struct{}, 4)
	prov := &fakeProvider{gate: gate, started: started, replies: [][]core.StreamEvent{textEvents("итог")}}
	project, err := NewProject(Options{
		Slots: []SlotSpec{
			{Role: OrchestratorRole, Model: "orch", BudgetTokens: 100},
			{Role: "worker", Model: "work", BudgetTokens: 100},
		},
		Provider: fakeResolver{"orch": prov, "work": prov},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Shutdown()
	ctx := context.Background()

	// The task tools exist only for the orchestrator slot.
	orchSlot, _ := project.Slot(OrchestratorRole)
	for _, name := range []string{"spawn_task", "check_task", "collect_result"} {
		if _, ok := orchSlot.tools.Get(name); !ok {
			t.Errorf("orchestrator slot misses the tool %q", name)
		}
	}
	workerSlot, _ := project.Slot("worker")
	if _, ok := workerSlot.tools.Get("spawn_task"); ok {
		t.Error("worker slot has the spawn_task tool")
	}

	spawn := spawnTaskTool{project}
	out, err := spawn.Run(ctx, json.RawMessage(`{"role":"worker","prompt":"задача"}`))
	if err != nil {
		t.Fatal(err)
	}
	if out != "задача t1 передана в слот worker" {
		t.Errorf("spawn_task = %q", out)
	}
	if _, err := spawn.Run(ctx, json.RawMessage(`{"role":"worker"}`)); err == nil {
		t.Error("spawn_task accepted a missing prompt")
	}
	if _, err := spawn.Run(ctx, json.RawMessage(`not json`)); err == nil {
		t.Error("spawn_task accepted broken arguments")
	}
	if _, err := spawn.Run(ctx, json.RawMessage(`{"role":"nosuch","prompt":"п"}`)); err == nil {
		t.Error("spawn_task accepted an unknown slot")
	}

	check := checkTaskTool{project}
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("task did not start")
	}
	out, err = check.Run(ctx, json.RawMessage(`{"taskID":"t1"}`))
	if err != nil || out != "t1: выполняется" {
		t.Errorf("check_task while running = %q, %v", out, err)
	}
	if _, err := check.Run(ctx, json.RawMessage(`{"taskID":"t9"}`)); err == nil {
		t.Error("check_task accepted an unknown task")
	}

	// collect_result waits for the task and returns its result.
	collect := collectResultTool{project}
	done := make(chan string, 1)
	go func() {
		out, err := collect.Run(ctx, json.RawMessage(`{"taskID":"t1"}`))
		if err != nil {
			out = "ошибка: " + err.Error()
		}
		done <- out
	}()
	select {
	case out := <-done:
		t.Errorf("collect_result returned before the task finished: %q", out)
	case <-time.After(100 * time.Millisecond):
	}
	close(gate)
	select {
	case out := <-done:
		if !strings.Contains(out, "итог") {
			t.Errorf("collect_result = %q", out)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("collect_result did not return")
	}

	// A cancelled task is reported as an error, and so is a failed one.
	for _, test := range []struct {
		state string
		err   error
		want  string
	}{
		{StateCancelled, errors.New("отмена"), "отменена"},
		{StateFailed, errors.New("сбой"), "сбой"},
	} {
		task := &Task{ID: "tx", Role: "worker", state: test.state, err: test.err, done: make(chan struct{})}
		close(task.done)
		project.mu.Lock()
		project.tasks["tx"] = task
		project.mu.Unlock()
		_, err := (collectResultTool{project}).Run(ctx, json.RawMessage(`{"taskID":"tx"}`))
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("collect_result of a %s task = %v, want %q", test.state, err, test.want)
		}
	}
}

// TestProjectRemoteWorkspaceIsBuiltOnFirstTask checks that a slot over a remote
// workspace does not connect while the project starts: a host that is down fails
// its task with the builder's message and leaves the other slots running, and
// the connection is tried once per task, not once per project.
func TestProjectRemoteWorkspaceIsBuiltOnFirstTask(t *testing.T) {
	prov := &fakeProvider{replies: [][]core.StreamEvent{textEvents("готово")}}
	attempts := 0
	project, err := NewProject(Options{
		Slots: []SlotSpec{
			{Role: "worker", Model: "m", BudgetTokens: 1000,
				Tools:     []string{"read_file"},
				Workspace: WorkspaceSpec{Type: WorkspaceSSH, Host: "box", User: "alice"}},
			{Role: "other", Model: "m", BudgetTokens: 1000},
		},
		Provider: fakeResolver{"m": prov},
		NewSlotTools: func(spec SlotSpec) (*core.ToolRegistry, error) {
			if !spec.Workspace.IsSSH() {
				return core.NewToolRegistry(), nil
			}
			attempts++
			return nil, errors.New("хост box недоступен")
		},
	})
	if err != nil {
		t.Fatalf("the project refused to start although the host is only needed later: %v", err)
	}
	defer project.Shutdown()
	if attempts != 0 {
		t.Errorf("the builder ran %d times while the project started, want 0", attempts)
	}

	task, err := project.Spawn("worker", "задача", "cli")
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, task)
	if task.State() != StateFailed || !strings.Contains(task.Err().Error(), "хост box недоступен") {
		t.Errorf("task = %q, %v, want the workspace failure", task.State(), task.Err())
	}
	if attempts != 1 {
		t.Errorf("the builder ran %d times, want 1", attempts)
	}

	// The other slot works: one broken host does not stop the project.
	fine, err := project.Spawn("other", "задача", "cli")
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, fine)
	if fine.State() != StateDone || fine.Result() != "готово" {
		t.Errorf("the other task = %q, %v", fine.State(), fine.Err())
	}
	// The failed slot reports the same failure again on its next task.
	again, err := project.Spawn("worker", "ещё раз", "cli")
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, again)
	if again.State() != StateFailed || attempts != 2 {
		t.Errorf("task = %q, builder ran %d times, want a failure and 2 attempts", again.State(), attempts)
	}
}

// TestProjectLocalWorkspaceFailsFast checks that a local workspace the
// specification cannot satisfy is reported before the project starts.
func TestProjectLocalWorkspaceFailsFast(t *testing.T) {
	prov := &fakeProvider{replies: [][]core.StreamEvent{textEvents("готово")}}
	_, err := NewProject(Options{
		Slots: []SlotSpec{{Role: "worker", Model: "m", BudgetTokens: 100,
			Tools:     []string{"read_file"},
			Workspace: WorkspaceSpec{Type: WorkspaceLocal, Root: t.TempDir()}}},
		Provider: fakeResolver{"m": prov},
		NewSlotTools: func(SlotSpec) (*core.ToolRegistry, error) {
			return nil, errors.New("нет такого каталога")
		},
	})
	if err == nil || !strings.Contains(err.Error(), "нет такого каталога") {
		t.Errorf("NewProject() = %v, want the failure of the local workspace", err)
	}
}

// TestMainRoleSlot checks the main role of the interface chat: a slot marked
// Main gets the task tools like the reserved orchestrator does, the project
// reports it, and a second main is refused.
func TestMainRoleSlot(t *testing.T) {
	prov := &fakeProvider{replies: [][]core.StreamEvent{textEvents("ок")}}
	resolver := fakeResolver{"m": prov}
	project, err := NewProject(Options{
		Slots: []SlotSpec{
			{Role: "оркестратор", Model: "m", Main: true, BudgetTokens: 100},
			{Role: "кодер", Model: "m", BudgetTokens: 100},
		},
		Provider: resolver,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Shutdown()
	if project.MainRole() != "оркестратор" {
		t.Errorf("MainRole() = %q", project.MainRole())
	}
	if project.Main() == nil {
		t.Fatal("Main() = nil")
	}
	main, _ := project.Slot("оркестратор")
	for _, name := range []string{"spawn_task", "check_task", "collect_result"} {
		if _, ok := main.tools.Get(name); !ok {
			t.Errorf("the main slot misses the tool %q", name)
		}
	}
	worker, _ := project.Slot("кодер")
	if _, ok := worker.tools.Get("spawn_task"); ok {
		t.Error("the worker has the spawn_task tool")
	}

	// A second main slot is a mistake in the specification.
	if _, err := NewProject(Options{
		Slots: []SlotSpec{
			{Role: "а", Model: "m", Main: true, BudgetTokens: 1},
			{Role: "б", Model: "m", Main: true, BudgetTokens: 1},
		},
		Provider: resolver,
	}); err == nil {
		t.Error("accepted two main slots")
	}
}

// TestSetRolesLive checks the live application of a new team: a role that
// keeps its definition switches its model in place and carries the
// conversation over; a role whose definition changed is rebuilt with its
// conversation carried over; an added role gets a slot; a removed one stops
// and its tasks settle as cancelled.
func TestSetRolesLive(t *testing.T) {
	prov := &fakeProvider{replies: [][]core.StreamEvent{
		textEvents("ответ на первый"),
		textEvents("ответ на второй"),
	}}
	project, err := NewProject(Options{
		Slots: []SlotSpec{
			{Role: "оркестратор", Model: "m", Main: true, BudgetTokens: 100},
			{Role: "кодер", Model: "m", BudgetTokens: 100},
		},
		Provider: fakeResolver{"m": prov, "m2": prov},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Shutdown()

	// The conversation of the coder slot.
	task, err := project.Spawn("кодер", "первый", "cli")
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, task)

	// Apply a new team: the orchestrator switches its model, the coder gets a
	// new system prompt (so it is rebuilt), and a new role is added.
	err = project.SetRoles([]SlotSpec{
		{Role: "оркестратор", Model: "m2", Main: true, BudgetTokens: 100},
		{Role: "кодер", Model: "m", System: "новая системная", BudgetTokens: 100},
		{Role: "новый", Model: "m", BudgetTokens: 100},
	})
	if err != nil {
		t.Fatal(err)
	}

	// The orchestrator switched its model in place.
	orch, ok := project.Slot("оркестратор")
	if !ok {
		t.Fatal("orchestrator slot is gone")
	}
	if orch.Model() != "m2" {
		t.Errorf("orchestrator model = %q, want m2", orch.Model())
	}
	// The coder was rebuilt with the new system prompt and its conversation.
	coder, ok := project.Slot("кодер")
	if !ok {
		t.Fatal("coder slot is gone")
	}
	if coder.System() != "новая системная" {
		t.Errorf("coder system = %q, want the new prompt", coder.System())
	}
	if len(coder.History()) == 0 {
		t.Error("the coder lost its conversation on the rebuild")
	}
	// The new role has a slot.
	if _, ok := project.Slot("новый"); !ok {
		t.Error("the added role has no slot")
	}
	if project.MainRole() != "оркестратор" {
		t.Errorf("MainRole() = %q, want оркестратор", project.MainRole())
	}

	// Apply a team that removes the coder: its slot stops.
	err = project.SetRoles([]SlotSpec{
		{Role: "оркестратор", Model: "m2", Main: true, BudgetTokens: 100},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := project.Slot("кодер"); ok {
		t.Error("the removed coder slot is still there")
	}
	if _, ok := project.Slot("новый"); ok {
		t.Error("the removed new slot is still there")
	}
}

// TestSetRolesRefusesBadTeams checks the refusals: more than one main, and a
// model the provider does not know.
func TestSetRolesRefusesBadTeams(t *testing.T) {
	prov := &fakeProvider{replies: [][]core.StreamEvent{textEvents("ок")}}
	project, err := NewProject(Options{
		Slots:    []SlotSpec{{Role: "worker", Model: "m", BudgetTokens: 100}},
		Provider: fakeResolver{"m": prov},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Shutdown()

	// Two main roles.
	if err := project.SetRoles([]SlotSpec{
		{Role: "а", Model: "m", Main: true, BudgetTokens: 1},
		{Role: "б", Model: "m", Main: true, BudgetTokens: 1},
	}); err == nil {
		t.Error("accepted two main roles")
	}
	// An unknown model.
	if err := project.SetRoles([]SlotSpec{
		{Role: "worker", Model: "nosuch", BudgetTokens: 1},
	}); err == nil {
		t.Error("accepted an unknown model")
	}
}
