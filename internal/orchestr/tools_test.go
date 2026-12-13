package orchestr

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"agentum/internal/agentlog"
	"agentum/internal/core"
)

// TestTaskControlTools checks the tools the orchestrator uses to watch and
// pull its workers: list_tasks reports the running tasks, cancel_task stops
// one, and both refuse malformed input.
func TestTaskControlTools(t *testing.T) {
	gate := make(chan struct{})
	started := make(chan struct{}, 1)
	worker := &fakeProvider{
		replies: [][]core.StreamEvent{textEvents("готово")},
		gate:    gate, started: started,
	}
	project, err := NewProject(Options{
		Slots: []SlotSpec{
			{Role: OrchestratorRole, Model: "orch", BudgetTokens: 10000},
			{Role: "worker", Model: "work", BudgetTokens: 10000},
		},
		Provider: fakeResolver{"orch": &fakeProvider{replies: [][]core.StreamEvent{textEvents("ок")}}, "work": worker},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Shutdown()
	ctx := context.Background()

	// An empty project lists nothing.
	out, err := (listTasksTool{project}).Run(ctx, json.RawMessage(`{}`))
	if err != nil || !strings.Contains(out, "задач нет") {
		t.Fatalf("list_tasks on an empty project = %q, %v", out, err)
	}

	// A running task shows up with its role and state.
	task, err := project.Spawn("worker", "сделай отчёт", "cli")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the worker task never started")
	}
	out, err = (listTasksTool{project}).Run(ctx, json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{task.ID, "worker", "сделай отчёт"} {
		if !strings.Contains(out, want) {
			t.Errorf("list_tasks misses %q: %q", want, out)
		}
	}

	// cancel_task pulls it.
	out, err = (cancelTaskTool{project}).Run(ctx, json.RawMessage(`{"taskID":"`+task.ID+`"}`))
	if err != nil || !strings.Contains(out, task.ID) {
		t.Fatalf("cancel_task = %q, %v", out, err)
	}
	waitDone(t, task)
	if task.State() != StateCancelled {
		t.Errorf("task state = %q, want cancelled", task.State())
	}
	close(gate)

	// The refusals: an empty identifier and an unknown one.
	if _, err := (cancelTaskTool{project}).Run(ctx, json.RawMessage(`{"taskID":""}`)); err == nil {
		t.Error("cancel_task accepted an empty taskID")
	}
	if _, err := (cancelTaskTool{project}).Run(ctx, json.RawMessage(`{"taskID":"t999"}`)); err == nil {
		t.Error("cancel_task accepted an unknown taskID")
	}
	if _, err := (listTasksTool{project}).Run(ctx, json.RawMessage(`{"limit":"много"}`)); err == nil {
		t.Error("list_tasks accepted a broken limit")
	}
}

// TestTaskControlToolsRegistered checks that the orchestrator slot carries
// the control tools next to the delegation ones.
func TestTaskControlToolsRegistered(t *testing.T) {
	project, err := NewProject(Options{
		Slots:    []SlotSpec{{Role: OrchestratorRole, Model: "orch", BudgetTokens: 10000}},
		Provider: fakeResolver{"orch": &fakeProvider{replies: [][]core.StreamEvent{textEvents("ок")}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Shutdown()
	slot, ok := project.Slot(OrchestratorRole)
	if !ok {
		t.Fatal("the orchestrator slot is missing")
	}
	names := slot.Tools()
	have := make(map[string]bool, len(names))
	for _, name := range names {
		have[name] = true
	}
	for _, name := range []string{"spawn_task", "check_task", "collect_result", "list_tasks", "cancel_task", "send_message"} {
		if !have[name] {
			t.Errorf("the orchestrator slot has no %s: %v", name, names)
		}
	}
}

// blockingWait is a pool tool named wait: it holds the worker inside one step
// until the test releases it, so a steering message can arrive mid-run.
type blockingWait struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (w *blockingWait) Name() string        { return "wait" }
func (w *blockingWait) Description() string { return "пауза" }
func (w *blockingWait) Parameters() map[string]any {
	return map[string]any{"type": "object"}
}

func (w *blockingWait) Run(ctx context.Context, _ json.RawMessage) (string, error) {
	w.once.Do(func() { close(w.entered) })
	select {
	case <-w.release:
		return "продолжаю", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// TestSendMessageTool walks the whole steering path: the orchestrator sends a
// message into a running task, the worker reads it on its next step, the
// delivery lands in the journal, and a task that no longer runs refuses the
// message.
func TestSendMessageTool(t *testing.T) {
	wait := &blockingWait{entered: make(chan struct{}), release: make(chan struct{})}
	pool := core.NewToolRegistry()
	if err := pool.Register(wait); err != nil {
		t.Fatal(err)
	}
	worker := &fakeProvider{replies: [][]core.StreamEvent{
		toolCallReply("w1", "wait", `{}`),
		textEvents("учёл уточнение"),
	}}
	project, err := NewProject(Options{
		Slots: []SlotSpec{
			{Role: OrchestratorRole, Model: "orch", BudgetTokens: 10000},
			{Role: "worker", Model: "work", BudgetTokens: 10000, Tools: []string{"wait"}},
		},
		Provider: fakeResolver{"orch": &fakeProvider{replies: [][]core.StreamEvent{textEvents("ок")}}, "work": worker},
		Pool:     pool,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Shutdown()
	ctx := context.Background()

	task, err := project.Spawn("worker", "делай долго", "cli")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-wait.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the worker never reached its step")
	}

	// The message arrives while the worker holds its step.
	out, err := (sendMessageTool{project}).Run(ctx, json.RawMessage(`{"taskID":"`+task.ID+`","message":"используй метод Б"}`))
	if err != nil || !strings.Contains(out, task.ID) {
		t.Fatalf("send_message = %q, %v", out, err)
	}
	// The delivery is journaled next to the work it steered.
	if at := journalFinder(project.journal.Snapshot(), "worker", agentlog.KindMessageSent, "task", task.ID); at < 0 {
		t.Error("the journal misses the message_sent event")
	}

	// The refusals: an empty message, an unknown task, and a settled one.
	if _, err := (sendMessageTool{project}).Run(ctx, json.RawMessage(`{"taskID":"`+task.ID+`","message":"  "}`)); err == nil {
		t.Error("send_message accepted an empty message")
	}
	if _, err := (sendMessageTool{project}).Run(ctx, json.RawMessage(`{"taskID":"t999","message":"привет"}`)); err == nil {
		t.Error("send_message accepted an unknown taskID")
	}
	if _, err := (sendMessageTool{project}).Run(ctx, json.RawMessage(`{"taskID":"","message":"привет"}`)); err == nil {
		t.Error("send_message accepted an empty taskID")
	}

	close(wait.release)
	waitDone(t, task)
	if task.State() != StateDone || task.Result() != "учёл уточнение" {
		t.Fatalf("task = %q, %q, %v", task.State(), task.Result(), task.Err())
	}

	// The worker read the message: its second request ends with it as a user
	// turn right after the tool result.
	requests := worker.requests()
	if len(requests) != 2 {
		t.Fatalf("worker served %d requests, want 2", len(requests))
	}
	last := requests[1]
	if len(last) == 0 || last[len(last)-1].Role != "user" || !strings.Contains(last[len(last)-1].Content, "метод Б") {
		t.Errorf("the second request misses the steering message: %+v", last)
	}

	// Once the task is settled, the message no longer arrives.
	if _, err := (sendMessageTool{project}).Run(ctx, json.RawMessage(`{"taskID":"`+task.ID+`","message":"ещё раз"}`)); err == nil {
		t.Error("send_message reached a settled task")
	}
}
