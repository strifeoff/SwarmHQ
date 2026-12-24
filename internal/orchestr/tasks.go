package orchestr

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"agentum/internal/agentlog"
	"agentum/internal/core"
	"agentum/internal/policy"
)

// The states a task goes through.
const (
	StateRunning   = "running"
	StateDone      = "done"
	StateFailed    = "failed"
	StateCancelled = "cancelled"
)

// slotQueue bounds how many tasks may wait in one slot.
const slotQueue = 32

// Task is one unit of work running in a slot. The identifying fields are set
// at spawn; the outcome fields are filled when the task settles.
type Task struct {
	Model      string
	child      *policy.DataPolicy
	reassigned bool
	isolated   bool
	ID         string
	Role       string
	Prompt     string
	// Images carries the data URLs of the files attached to the question,
	// empty for every task without an attachment.
	Images []string
	// Source tells where the task came from: "cli" for the user, "model" for
	// a delegation by the orchestrator.
	Source string

	proj   *Project
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu         sync.Mutex
	state      string
	result     string
	artifacts  []string
	settleOnce sync.Once
	stopParent func() bool
	err        error
}

// State returns the current state of the task.
func (t *Task) State() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state
}

// Result returns the reply text of a done task.
func (t *Task) Result() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.result
}

// Artifact returns the paths of the files the task wrote, joined with commas.
func (t *Task) Artifact() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.Join(t.artifacts, ", ")
}

// Err returns the error that ended a failed or cancelled task.
func (t *Task) Err() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.err
}

// Done is closed when the task settles.
func (t *Task) Done() <-chan struct{} { return t.done }

// attachArtifacts notes the files written while the task ran.
func (t *Task) attachArtifacts(paths []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.artifacts = append(t.artifacts, paths...)
}

// settle finalizes the task: it records the closing event, notifies the
// project, and closes the done channel. It runs at most once.
func (t *Task) settle(state, result string, err error) {
	t.settleOnce.Do(func() {
		if t.stopParent != nil {
			t.stopParent()
		}
		t.mu.Lock()
		t.state, t.result, t.err = state, result, err
		t.mu.Unlock()
		kind := agentlog.KindTaskDone
		payload := map[string]string{"task": t.ID, "role": t.Role}
		switch state {
		case StateFailed:
			kind = agentlog.KindTaskFailed
			if err != nil {
				payload["error"] = clip(err.Error(), 300)
			}
		case StateCancelled:
			kind = agentlog.KindTaskCancelled
		case StateDone:
			payload["result"] = clip(result, 200)
		}
		t.proj.journal.Record(t.Role, kind, payload)
		if t.proj.onTaskDone != nil {
			t.proj.onTaskDone(t)
		}
		close(t.done)
	})
}

// Spawn starts a task in a slot. The source tells where the task came from:
// "cli" for the user, "model" for a delegation by the orchestrator. The task
// runs on the slot goroutine; wait for task.Done to learn its outcome.
func (p *Project) Spawn(role, prompt, source string) (*Task, error) {
	return p.spawn(p.ctx, role, prompt, source, "", nil, Routing{}, nil)
}

// SpawnWithImages starts a task whose question carries image attachments:
// the data URLs travel with the task and reach the model as content parts of
// the user message. It is the chat path; Spawn stays the plain-text one.
func (p *Project) SpawnWithImages(role, prompt, source string, images []string) (*Task, error) {
	return p.spawn(p.ctx, role, prompt, source, "", nil, Routing{}, images)
}

type chatMCPKey struct{}

// SpawnWithMCP scopes the selected tools to one turn and its delegated tasks.
func (p *Project) SpawnWithMCP(role, prompt, source string, images []string, tools *core.ToolRegistry) (*Task, error) {
	return p.spawn(context.WithValue(p.ctx, chatMCPKey{}, tools), role, prompt, source, "", nil, Routing{}, images)
}

func (p *Project) spawn(parent context.Context, role, prompt, source, target string, child *policy.DataPolicy, cfg Routing, images []string) (*Task, error) {
	slot, ok := p.Slot(role)
	if !ok {
		return nil, fmt.Errorf("orchestr: unknown slot role %q", role)
	}
	if err := p.ctx.Err(); err != nil {
		return nil, fmt.Errorf("orchestr: project is shut down: %w", err)
	}
	if strings.TrimSpace(prompt) == "" && len(images) == 0 {
		return nil, fmt.Errorf("orchestr: empty prompt for slot %q", role)
	}
	p.mu.Lock()
	if cfg.Enabled {
		limit := cfg.Max
		if !cfg.Parallel || limit < 1 {
			limit = 1
		}
		running := 0
		for _, other := range p.tasks {
			if other.Source == sourceModel && other.State() == StateRunning {
				running++
			}
		}
		if running >= limit {
			p.mu.Unlock()
			return nil, errors.New("достигнут предел параллельных задач, дождись результата")
		}
	}
	p.seq++
	task := &Task{
		Model: target, child: child, isolated: cfg.Enabled,
		ID:     fmt.Sprintf("t%d", p.seq),
		Role:   role,
		Prompt: prompt,
		Images: slices.Clone(images),
		Source: source,
		state:  StateRunning,
		done:   make(chan struct{}),
		proj:   p,
	}
	base := p.ctx
	if tools, ok := parent.Value(chatMCPKey{}).(*core.ToolRegistry); ok && p.policy.AllowsInternetTool() && (child == nil || child.AllowInternetTools) {
		base = context.WithValue(base, chatMCPKey{}, tools)
	}
	task.ctx, task.cancel = context.WithCancel(base)
	if cfg.Enabled {
		stop := context.AfterFunc(parent, task.cancel)
		task.stopParent = stop
	}
	p.tasks[task.ID] = task
	p.taskOrder = append(p.taskOrder, task.ID)
	p.mu.Unlock()
	// The spawn is recorded before the task is queued, so the journal never
	// shows a turn without its spawn.
	p.journal.Record(role, agentlog.KindTaskSpawned, map[string]string{
		"task": task.ID, "role": role, "source": source, "model": target, "prompt": clip(prompt, 200),
	})
	select {
	case slot.queue <- task:
		return task, nil
	default:
		err := fmt.Errorf("orchestr: slot %q queue is full", role)
		task.settle(StateFailed, "", err)
		return nil, err
	}
}

// Task returns the task with the given identifier.
func (p *Project) Task(id string) (*Task, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	task, ok := p.tasks[id]
	if !ok {
		return nil, fmt.Errorf("orchestr: unknown task %q", id)
	}
	return task, nil
}

// Cancel cancels one running or queued task. Cancelling an already finished
// task does nothing.
func (p *Project) Cancel(id string) error {
	task, err := p.Task(id)
	if err != nil {
		return err
	}
	if task.State() == StateRunning {
		task.cancel()
	}
	return nil
}

// CancelAll cancels every running and queued task.
func (p *Project) CancelAll() {
	p.mu.Lock()
	tasks := make([]*Task, 0, len(p.tasks))
	for _, task := range p.tasks {
		tasks = append(tasks, task)
	}
	p.mu.Unlock()
	for _, task := range tasks {
		if task.State() == StateRunning {
			task.cancel()
		}
	}
}

// SendMessage delivers a steering message to a running task: the worker sees
// the message on its next step and takes it into account, without the
// orchestrator cancelling the task and spawning a new one. A task that is
// still queued or already settled refuses the message, so the caller can
// tell the guidance did not arrive.
func (p *Project) SendMessage(id, message string) error {
	task, err := p.Task(id)
	if err != nil {
		return err
	}
	if strings.TrimSpace(message) == "" {
		return errors.New("orchestr: пустое сообщение")
	}
	slot, ok := p.Slot(task.Role)
	if !ok {
		return fmt.Errorf("orchestr: неизвестный слот %q", task.Role)
	}
	if !slot.injectTask(task, message) {
		return fmt.Errorf("orchestr: задача %s сейчас не выполняется (в очереди или уже завершена): сообщение не доставлено", id)
	}
	p.journal.Record(task.Role, agentlog.KindMessageSent, map[string]string{
		"task": task.ID, "message": clip(message, 200),
	})
	return nil
}

// Shutdown cancels the project context, which stops every slot, and waits for
// the slot goroutines to return. Queued tasks are reported as cancelled.
func (p *Project) Shutdown() {
	p.cancel()
	p.wg.Wait()
}
