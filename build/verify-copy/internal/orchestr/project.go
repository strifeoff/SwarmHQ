// Package orchestr runs multi-slot projects. Every slot is one independent
// participant with its own session, tools, goroutine, and token budget; the
// slot with the reserved role "orchestrator" delegates work to the other
// slots through the task tools (spawn_task, check_task, collect_result), and
// every step of every slot is recorded in the event journal.
package orchestr

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"

	"agentum/internal/agentlog"
	"agentum/internal/core"
	"agentum/internal/policy"
	"agentum/internal/providers/openai"
)

// ErrBudgetExceeded reports that a slot reached its token budget: the slot
// refuses further requests until the project runs with a larger budget.
var ErrBudgetExceeded = errors.New("orchestr: slot token budget exceeded")

// ProviderResolver serves the requests of the slots through the configured
// providers. *providers.Registry satisfies it.
type ProviderResolver interface {
	// Resolve maps a model reference to the provider and the concrete model ID.
	Resolve(ref string) (core.Provider, string, error)
	// ProviderFor reports the provider that would serve the reference: its
	// name, endpoint, and whether it stays local. The data policy of the
	// project checks it before every outgoing action.
	ProviderFor(ref string) (policy.ProviderInfo, error)
	// ChatStreamUsage serves one request through the resolved reference, with
	// the fallback and the accounting of the registry, and reports the tokens
	// of the answer to onUsage.
	ChatStreamUsage(ctx context.Context, ref string, messages []core.Message, tools []core.ToolSpec, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error
}

// usageReporter is implemented by providers that report exact token usage.
type usageReporter interface {
	ChatStreamUsage(ctx context.Context, model string, messages []core.Message, tools []core.ToolSpec, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error
}

// Options builds one Project.
type Options struct {
	Network Network
	// Slots are the slot specifications, in order.
	Slots []SlotSpec
	// Provider serves the requests of every slot; required.
	Provider ProviderResolver
	// Pool holds the tools the slots draw from; nil means no pool tools.
	Pool *core.ToolRegistry
	// NewSlotTools, when set, builds the tool registry of every slot instead of
	// taking the tools from Pool. This is what lets a slot work in the workspace
	// it names in its specification, which may live on another host. It runs
	// once per slot, before the slot starts.
	NewSlotTools func(spec SlotSpec) (*core.ToolRegistry, error)
	// Journal records the events of the project; nil creates a private one.
	Journal *agentlog.Journal
	// Policy is the data flow policy of the project. When set, every model
	// request, every fallback, every delegation, and every internet tool is
	// checked against it before the action leaves, and the effective policy is
	// recorded as a policy_project_start event. Nil means the project does not
	// restrict the data flow.
	Policy *policy.Effective
	// OnTaskDone runs on the slot goroutine right after a task finished,
	// before its done channel closes.
	OnTaskDone func(task *Task)
}

// Project owns the slots of one run. It is safe for concurrent use.
type Project struct {
	network      Network
	journal      *agentlog.Journal
	provider     ProviderResolver
	policy       *policy.Effective
	pool         *core.ToolRegistry
	newSlotTools func(spec SlotSpec) (*core.ToolRegistry, error)
	slots        []*Slot
	byRole       map[string]*Slot
	order        []string
	main         string // the role of the main slot, empty when none is marked
	tasks        map[string]*Task
	taskOrder    []string
	seq          int
	mu           sync.Mutex
	ctx          context.Context
	cancel       context.CancelFunc
	wg           sync.WaitGroup
	onTaskDone   func(*Task)
}

// NewProject builds the slots, validates them against the tool pool, and
// starts one goroutine per slot.
func NewProject(opts Options) (*Project, error) {
	if opts.Provider == nil {
		return nil, errors.New("orchestr: a provider resolver is required")
	}
	// A project may start with no slots: the interface chat runs this way until
	// the user adds the first role, and every entry point then refuses the work
	// with a clear message instead of crashing.
	journal := opts.Journal
	if journal == nil {
		journal = agentlog.NewJournal(0)
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &Project{
		network:      opts.Network,
		journal:      journal,
		provider:     opts.Provider,
		policy:       opts.Policy,
		pool:         opts.Pool,
		newSlotTools: opts.NewSlotTools,
		byRole:       make(map[string]*Slot),
		tasks:        make(map[string]*Task),
		ctx:          ctx,
		cancel:       cancel,
		onTaskDone:   opts.OnTaskDone,
	}
	if p.policy != nil {
		// The journal always shows the rules the run obeys: the effective
		// policy after validation, before any slot starts.
		journal.Record("project", agentlog.KindPolicyProjectStart, map[string]string{
			"policy": p.policy.Describe(),
		})
	}
	for _, spec := range opts.Slots {
		if spec.Main {
			if p.main != "" {
				cancel()
				p.wg.Wait()
				return nil, fmt.Errorf("orchestr: more than one main slot: %q and %q", p.main, spec.Role)
			}
			p.main = spec.Role
		}
		slot, err := p.newSlot(spec)
		if err != nil {
			cancel()
			p.wg.Wait()
			return nil, err
		}
		p.slots = append(p.slots, slot)
		p.byRole[spec.Role] = slot
		p.order = append(p.order, spec.Role)
	}
	return p, nil
}

// newSlot builds one slot: its tool registry, its budgeted provider, and its
// session, and starts the goroutine that runs its tasks.
func (p *Project) newSlot(spec SlotSpec) (*Slot, error) {
	_, model, err := p.provider.Resolve(spec.Model)
	if err != nil {
		return nil, fmt.Errorf("orchestr: slot %q: %w", spec.Role, err)
	}
	// The data policy is checked before the project starts: a slot whose
	// model is served by a forbidden provider never runs, and the refusal is
	// recorded as a policy_denied event.
	info, err := p.provider.ProviderFor(spec.Model)
	if err != nil {
		return nil, fmt.Errorf("orchestr: slot %q: %w", spec.Role, err)
	}
	if err := p.checkPolicy(spec.Role, info); err != nil {
		return nil, fmt.Errorf("orchestr: slot %q: %w", spec.Role, err)
	}
	slot := &Slot{
		proj:      p,
		role:      spec.Role,
		model:     spec.Model,
		binding:   model,
		reasoning: spec.Reasoning,
		budget:    spec.BudgetTokens,
		limits:    spec.Limits,
		workspace: spec.Workspace,
		journal:   p.journal,
		queue:     make(chan *Task, slotQueue),
		doneChan:  make(chan struct{}),
	}
	slot.provider = &budgeted{slot: slot}
	slot.spec = spec
	slot.tools = core.NewToolRegistry()
	slot.session = core.NewSession(slot.provider, spec.Model).
		SetSystem(spec.System).
		SetTools(slot.tools).
		SetObserver(slot.observe)
	if spec.Workspace.IsSSH() {
		// The tools of a remote slot are built on its first task: a host that is
		// down is a condition of the moment, and it must fail that task alone
		// instead of the whole project. The command line can still check the
		// connection with /connect before any task runs.
		slot.pending = true
	} else if err := p.fillTools(slot, spec); err != nil {
		// A directory that cannot be opened is a mistake in the specification,
		// so the project refuses to start and says so.
		return nil, err
	}
	p.wg.Add(1)
	go slot.run()
	return slot, nil
}

// fillTools registers the tools of one slot into its registry: the named pool
// tools, wrapped so that written files become artifacts of the running task,
// plus the task tools for the orchestrator. When the project builds the tools of
// a slot itself, the registry it returns stands in for the pool.
func (p *Project) fillTools(slot *Slot, spec SlotSpec) error {
	tools := slot.tools
	pool := p.pool
	if p.newSlotTools != nil {
		built, err := p.newSlotTools(spec)
		if err != nil {
			return fmt.Errorf("orchestr: slot %q: %w", spec.Role, err)
		}
		pool = built
	}
	if pool == nil {
		pool = core.NewToolRegistry()
	}
	for _, name := range spec.Tools {
		tool, ok := pool.Get(name)
		if !ok {
			return fmt.Errorf("orchestr: slot %q: unknown tool %q", spec.Role, name)
		}
		if argName, tracked := artifactTools[name]; tracked {
			tool = &artifactTool{Tool: tool, slot: slot, arg: argName}
		}
		// A tool that can reach the internet is guarded by the data policy
		// of the project, before it runs, no matter who calls it.
		tool = p.wrapInternet(slot, name, tool)
		if err := tools.Register(tool); err != nil {
			return fmt.Errorf("orchestr: slot %q: %w", spec.Role, err)
		}
	}
	if spec.Role == OrchestratorRole || spec.Main {
		if p.network != nil {
			for _, name := range []string{"list_nodes", "list_models", "get_node_status", "get_model_capabilities", "reassign_task"} {
				if err := tools.Register(catalogTool{p, name}); err != nil {
					return err
				}
			}
		}
		for _, tool := range []core.Tool{spawnTaskTool{p}, checkTaskTool{p}, collectResultTool{p}, listTasksTool{p}, cancelTaskTool{p}, sendMessageTool{p}} {
			if err := tools.Register(tool); err != nil {
				return fmt.Errorf("orchestr: slot %q: %w", spec.Role, err)
			}
		}
	}
	return nil
}

// SetRoles applies a new team of slots to the running project, live: the
// conversation continues without a restart of the program. A role that keeps
// its system prompt, tools, budget, workspace, and main mark keeps its slot —
// only the model switches in place, carrying the conversation and the spend
// over. A role whose definition changed is rebuilt, with its conversation
// carried over to the new slot; an added role gets a new slot; a removed one
// is stopped and its tasks are cancelled. The journal and the tasks of the
// other slots are untouched.
func (p *Project) SetRoles(specs []SlotSpec) error {
	mains := 0
	for _, spec := range specs {
		if spec.Main {
			mains++
		}
	}
	if mains > 1 {
		return fmt.Errorf("orchestr: главная роль нужна ровно одна (сейчас %d)", mains)
	}
	p.mu.Lock()
	stopped := p.ctx.Err() != nil
	p.mu.Unlock()
	if stopped {
		return errors.New("orchestr: проект остановлен")
	}

	// One plan entry per role of the new team: the slot it has now, if any,
	// and the built replacement, when the old slot cannot stay.
	type plan struct {
		spec SlotSpec
		old  *Slot
		next *Slot
	}
	plans := make([]plan, 0, len(specs))
	built := make([]*Slot, 0, len(specs))
	undo := func() {
		for _, slot := range built {
			retireSlot(slot)
		}
	}
	for _, spec := range specs {
		p.mu.Lock()
		old := p.byRole[spec.Role]
		p.mu.Unlock()
		switch {
		case old == nil:
			// A new role gets a new slot.
			next, err := p.newSlot(spec)
			if err != nil {
				undo()
				return err
			}
			built = append(built, next)
			plans = append(plans, plan{spec: spec, next: next})
		case sameDefinition(old, spec):
			// The slot stays as it is; only the model and the reasoning
			// effort may switch in place.
			if old.currentModel() != spec.Model {
				if err := old.SetModel(spec.Model); err != nil {
					undo()
					return err
				}
			}
			if old.Reasoning() != spec.Reasoning {
				if err := old.SetReasoning(spec.Reasoning); err != nil {
					undo()
					return err
				}
			}
			plans = append(plans, plan{spec: spec, old: old})
		default:
			// The definition changed: the slot is rebuilt, and the
			// conversation continues on the new one. The history is carried
			// over before the new slot can take a task — it is not in the
			// project maps yet.
			next, err := p.newSlot(spec)
			if err != nil {
				undo()
				return err
			}
			built = append(built, next)
			next.session.SetHistory(old.History())
			next.spend = old.Spent()
			plans = append(plans, plan{spec: spec, old: old, next: next})
		}
	}

	// The swap moves the maps onto the new team in one step, so a spawn in
	// flight finds the new team and never a slot on its way out.
	p.mu.Lock()
	seen := make(map[string]bool, len(specs))
	retired := make([]*Slot, 0)
	for _, pl := range plans {
		seen[pl.spec.Role] = true
		slot := pl.next
		if slot == nil {
			slot = pl.old
			slot.mu.Lock()
			slot.limits = pl.spec.Limits
			slot.mu.Unlock()
		}
		p.byRole[pl.spec.Role] = slot
		if pl.old != nil && pl.next != nil {
			retired = append(retired, pl.old)
		}
	}
	for role, slot := range p.byRole {
		if !seen[role] {
			retired = append(retired, slot)
			delete(p.byRole, role)
		}
	}
	slots := make([]*Slot, 0, len(plans))
	order := make([]string, 0, len(plans))
	main := ""
	for _, pl := range plans {
		slot := pl.next
		if slot == nil {
			slot = pl.old
		}
		slots = append(slots, slot)
		order = append(order, pl.spec.Role)
		if pl.spec.Main {
			main = pl.spec.Role
		}
	}
	p.slots = slots
	p.order = order
	p.main = main
	p.mu.Unlock()

	// The retired slots stop after the swap: their tasks settle, and settling
	// reports back to the project (the session save runs on it), so the stop
	// must not hold the project lock.
	for _, slot := range retired {
		retireSlot(slot)
	}
	return nil
}

// sameDefinition reports whether a slot can keep running under the new spec:
// the system prompt, the tools, the budget, the workspace, and the main mark
// are baked into the slot when it is built, so only the model can switch in
// place. Everything else means a rebuild.
func sameDefinition(slot *Slot, spec SlotSpec) bool {
	return slot.spec.System == spec.System &&
		slot.spec.BudgetTokens == spec.BudgetTokens &&
		slot.spec.Main == spec.Main &&
		slot.spec.Workspace == spec.Workspace &&
		sameToolSet(slot.spec.Tools, spec.Tools)
}

// sameToolSet compares two tool lists regardless of their order.
func sameToolSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	ca := append([]string(nil), a...)
	cb := append([]string(nil), b...)
	sort.Strings(ca)
	sort.Strings(cb)
	for i := range ca {
		if ca[i] != cb[i] {
			return false
		}
	}
	return true
}

// Roles returns the slot roles in specification order.
func (p *Project) Roles() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.order...)
}

// Slot returns the slot with the given role.
func (p *Project) Slot(role string) (*Slot, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	slot, ok := p.byRole[role]
	return slot, ok
}

// Orchestrator returns the first slot with the reserved orchestrator role, or
// nil when the project has none.
func (p *Project) Orchestrator() *Slot {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, slot := range p.slots {
		if slot.role == OrchestratorRole {
			return slot
		}
	}
	return nil
}

// Main returns the main slot of the project — the one marked with Main in its
// specification — or nil when the project has none. It receives the questions
// of the user and delegates the work through the task tools.
func (p *Project) Main() *Slot {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.main == "" {
		return nil
	}
	slot, ok := p.byRole[p.main]
	if !ok {
		return nil
	}
	return slot
}

// MainRole returns the role of the main slot, empty when the project has none.
func (p *Project) MainRole() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.main
}

// Journal returns the event journal of the project.
func (p *Project) Journal() *agentlog.Journal { return p.journal }

// Policy returns the data flow policy of the project, or nil when the project
// was built without one and does not restrict the data flow.
func (p *Project) Policy() *policy.Effective { return p.policy }

// Tasks returns every task created so far, oldest first, settled ones included.
// Interfaces use it to list the work of the project at once.
func (p *Project) Tasks() []*Task {
	p.mu.Lock()
	out := make([]*Task, 0, len(p.taskOrder))
	for _, id := range p.taskOrder {
		if task, ok := p.tasks[id]; ok {
			out = append(out, task)
		}
	}
	p.mu.Unlock()
	return out
}
