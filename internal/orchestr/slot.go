package orchestr

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"agentum/internal/agentlog"
	"agentum/internal/core"
	"agentum/internal/policy"
)

// errSlotRetired settles the tasks of a slot the team no longer has.
var errSlotRetired = errors.New("orchestr: слот удалён из состава")

// Slot is one independent participant of the project: its own session, its
// own tools, its own goroutine, and its own token budget.
type Slot struct {
	proj          *Project
	role          string
	spec          SlotSpec
	pending       bool   // the tools are built on the first task
	model         string // the reference as configured, like "lan/qwen3"
	binding       string // the concrete model ID the reference resolves to
	reasoning     string // the reasoning effort the slot asks of its model
	budget        int
	limits        *core.RoleLimits
	counters      Counters
	workspace     WorkspaceSpec
	tools         *core.ToolRegistry
	provider      core.Provider
	session       *core.Session
	activeSession *core.Session
	journal       *agentlog.Journal
	queue         chan *Task

	// done is closed when the team of the project no longer has this slot, so
	// the goroutine of the slot returns; doneOnce guards the single close.
	done     sync.Once
	doneChan chan struct{}

	mu              sync.Mutex
	thinking        *core.ThinkingBuffer
	thinkingIgnored bool
	stream          func(task *Task, ev core.StreamEvent) error
	current         *Task
	artifacts       []string
	spend           int
}

// run executes the tasks of the slot one by one on this goroutine, until the
// project is shut down or the slot is retired by SetRoles.
func (s *Slot) run() {
	defer s.proj.wg.Done()
	for {
		// A retired slot leaves at its next turn, before it picks up another
		// task, so a task queued before the retirement does not run after it.
		select {
		case <-s.doneChan:
			s.drainErr(errSlotRetired)
			return
		default:
		}
		select {
		case task := <-s.queue:
			s.execute(task)
		case <-s.doneChan:
			s.drainErr(errSlotRetired)
			return
		case <-s.proj.ctx.Done():
			s.drainErr(s.proj.ctx.Err())
			return
		}
	}
}

// drainErr settles the tasks that were queued but never started, with the
// given reason.
func (s *Slot) drainErr(err error) {
	for {
		select {
		case task := <-s.queue:
			task.settle(StateCancelled, "", err)
		default:
			return
		}
	}
}

// retireSlot stops one slot from outside, after the project maps have moved
// off it: its exit channel closes, the task in flight is cancelled so the
// session unwinds, and the queued tasks settle as cancelled. The caller does
// not wait for the goroutine — it returns at its next turn — and the settling
// runs without the project lock, because settling reports back to the project.
func retireSlot(s *Slot) {
	s.done.Do(func() { close(s.doneChan) })
	s.mu.Lock()
	current := s.current
	s.mu.Unlock()
	if current != nil {
		current.cancel()
	}
	s.drainErr(errSlotRetired)
}

// execute runs one task through the session of the slot and settles it.
func (s *Slot) execute(task *Task) {
	if err := task.ctx.Err(); err != nil {
		// Cancelled before it started.
		task.settle(StateCancelled, "", err)
		return
	}
	// A slot over a remote workspace builds its tools here, so a host that is
	// down fails this task with a clear message and leaves the rest of the
	// project running.
	if s.pending {
		s.mu.Lock()
		s.pending = false
		s.mu.Unlock()
		if err := s.proj.fillTools(s, s.spec); err != nil {
			// The workspace is still missing, so the next task tries again: a
			// host that comes back is worth waiting for.
			s.mu.Lock()
			s.pending = true
			s.mu.Unlock()
			task.settle(StateFailed, "", err)
			return
		}
	}
	s.mu.Lock()
	s.current = task
	s.counters.TaskSpent = 0
	s.counters.Compressed = false
	session := s.session
	if task.isolated {
		session = core.NewSession(s.provider, task.Model).SetSystem(s.spec.System).SetTools(s.tools).SetObserver(s.observe)
	}
	if s.limits != nil {
		session.SetRoleGuard(*s.limits)
	}
	s.activeSession = session
	s.artifacts = nil
	s.mu.Unlock()
	ref, _ := s.requestTarget()
	s.journal.Record(s.role, agentlog.KindTurnStart, map[string]string{
		"task": task.ID, "model": ref, "prompt": clip(task.Prompt, 200),
	})
	reply, err := s.runTurn(session, task)
	s.mu.Lock()
	s.current = nil
	// Messages of the finished task never reach the next one.
	session.ClearInbox()
	s.activeSession = nil
	paths := append([]string(nil), s.artifacts...)
	s.mu.Unlock()
	task.attachArtifacts(paths)
	switch {
	case err == nil:
		task.settle(StateDone, reply, nil)
	case task.ctx.Err() != nil:
		task.settle(StateCancelled, "", err)
	default:
		task.settle(StateFailed, "", err)
	}
}

// observe journals the tool activity of the slot and forwards the fragments
// to the streamer, if one is installed.
func (s *Slot) observe(ev core.StreamEvent) error {
	switch ev.Kind {
	case core.EventToolCall:
		if ev.Name != "" {
			// Only the first fragment of a call carries its name.
			s.journal.Record(s.role, agentlog.KindToolCall, map[string]string{
				"tool": ev.Name, "args": clip(ev.Arguments, 200),
			})
		}
	case core.EventToolResult:
		s.journal.Record(s.role, agentlog.KindToolResult, map[string]string{
			"tool": ev.Name, "output": clip(ev.Output, 300),
		})
	}
	s.mu.Lock()
	stream := s.stream
	current := s.current
	s.mu.Unlock()
	if stream != nil {
		// The running task is handed over so that a listener can tell the
		// answer of one question apart from the work of another task.
		return stream(current, ev)
	}
	return nil
}

// SetStreamer installs a callback invoked with every event of the slot and the
// task that is running, or nil when the event does not belong to a task. The
// CLI prints the orchestrator's answer with it; other interfaces pick the
// events of the task they follow. Install it before spawning tasks.
func (s *Slot) SetStreamer(fn func(task *Task, ev core.StreamEvent) error) {
	s.mu.Lock()
	s.stream = fn
	s.mu.Unlock()
}

// Role returns the role of the slot.
func (s *Slot) Role() string { return s.role }

// Model returns the model reference of the slot.
func (s *Slot) Model() string { return s.currentModel() }

func (s *Slot) ThinkingPreview() core.ThinkingPreview {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.thinking == nil {
		return core.ThinkingPreview{Ignored: s.thinkingIgnored}
	}
	return s.thinking.Snapshot()
}

// Reasoning returns the reasoning effort of the slot, empty when the model
// decides on its own.
func (s *Slot) Reasoning() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reasoning
}

// SetReasoning switches the reasoning effort of the slot in place. The effort
// must be one the interface offers; the next requests carry the new one, and
// no conversation is lost.
func (s *Slot) SetReasoning(effort string) error {
	if !core.ValidReasoning(effort) {
		return fmt.Errorf("orchestr: неизвестное усилие рассуждения %q", effort)
	}
	s.mu.Lock()
	s.reasoning = effort
	s.thinkingIgnored = false
	s.mu.Unlock()
	return nil
}

// currentModel returns the model reference of the slot under its lock.
func (s *Slot) currentModel() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.model
}

// currentBinding returns the concrete model ID the reference resolves to,
// under the slot lock.
func (s *Slot) currentBinding() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.binding
}

// SetModel switches the model reference of the slot. The reference must
// resolve, and the data policy of the project is checked again: a provider it
// forbids is refused with a policy_denied event, and the slot keeps its model.
func (s *Slot) SetModel(ref string) error {
	_, binding, err := s.proj.provider.Resolve(ref)
	if err != nil {
		return err
	}
	info, err := s.proj.provider.ProviderFor(ref)
	if err != nil {
		return err
	}
	if err := s.proj.checkPolicy(s.role, info); err != nil {
		return err
	}
	s.mu.Lock()
	if s.model != ref && s.current == nil {
		s.counters = Counters{}
	}
	s.model, s.binding = ref, binding
	s.mu.Unlock()
	return nil
}

// PolicyInfo reports the provider that serves the current model of the slot
// and whether the data policy of the project allows it. The boolean is false
// when the provider cannot be identified or the policy refuses it.
func (s *Slot) PolicyInfo() (policy.ProviderInfo, bool) {
	info, err := s.proj.provider.ProviderFor(s.currentModel())
	if err != nil {
		return info, false
	}
	return info, s.proj.policy == nil || s.proj.policy.AllowsProvider(info)
}

// Workspace returns the workspace the slot works in, as its specification names
// it: a local directory or a project tree on a remote host.
func (s *Slot) Workspace() WorkspaceSpec { return s.workspace }

// System returns the system prompt of the slot, empty when it has none.
func (s *Slot) System() string { return s.spec.System }

func (s *Slot) runTurn(session *core.Session, task *Task) (string, error) {
	if extra, ok := task.ctx.Value(chatMCPKey{}).(*core.ToolRegistry); ok {
		tools, err := s.tools.Subset(s.tools.Names())
		if err != nil {
			return "", err
		}
		for _, name := range extra.Names() {
			tool, _ := extra.Get(name)
			if err := tools.Register(tool); err != nil {
				return "", err
			}
		}
		session.SetTools(tools)
		defer session.SetTools(s.tools)
	}
	ctx, stop := s.Limits().AttemptContext(task.ctx)
	defer stop()
	answer, err := session.RunImages(ctx, task.Prompt, task.Images)
	if ctx.Err() != nil {
		return "", context.Cause(ctx)
	}
	return answer, err
}

// History returns a copy of the conversation history of the slot's session,
// without the system prompt. A run persists it between tasks.
func (s *Slot) History() []core.Message { return s.session.History() }

// RestoreHistory replaces the conversation history of the slot with a saved
// one, so a run picks the slot up where the last one left off. Call it before
// the first task of the slot: the session is only read on the slot goroutine.
func (s *Slot) RestoreHistory(history []core.Message) {
	s.session.SetHistory(history)
	s.mu.Lock()
	s.counters.ContextUsed = core.MessagesTokens(history)
	s.counters.ContextModel = s.model
	s.mu.Unlock()
}

// Budget returns the token allowance of the slot.
func (s *Slot) Budget() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.limits != nil {
		if s.limits.Unlimited {
			return 0
		}
		return s.limits.SessionTokens
	}
	return s.budget
}

// Spent returns the tokens the slot has spent so far.
func (s *Slot) Spent() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.spend
}

// Tools returns the names of the tools the slot offers to its model.
func (s *Slot) Tools() []string { return s.tools.Names() }

// RunningTask returns the ID of the task the slot is executing, or an empty
// string when the slot is idle.
func (s *Slot) RunningTask() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == nil {
		return ""
	}
	return s.current.ID
}

// addTokens grows the spend of the slot and returns the new total.
func (s *Slot) addTokens(n int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.spend += n
	s.counters.TaskSpent += n
	return s.spend
}

// recordArtifact notes a file written by the task currently running.
func (s *Slot) recordArtifact(path string) {
	s.mu.Lock()
	if s.current != nil {
		s.artifacts = append(s.artifacts, path)
	}
	s.mu.Unlock()
}

// inject delivers a steering message to the task the slot is executing right
// now; the agent loop of the session shows it to the model on its next step.
// It reports false when the slot runs no task — a queued or settled task does
// not take the message — so the caller can tell the user it did not arrive.
// Safe from another goroutine: the inbox of the session is guarded on its own,
// and clearing it after a task happens under the same lock, so a message can
// never leak into the next task.
func (s *Slot) inject(message string) bool { return s.injectTask(nil, message) }
func (s *Slot) injectTask(task *Task, message string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == nil || s.activeSession == nil || (task != nil && task != s.current) {
		return false
	}
	return s.activeSession.Inject(message)
}
