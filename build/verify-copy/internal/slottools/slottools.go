// Package slottools builds the tools of one slot from the workspace the slot
// names in its specification. A local slot works in a directory of this machine
// and shares the tools of the run; an ssh slot works in a project tree on a
// remote host and gets its own connection. Both end up with the same set of
// tools, so a model does not notice the difference and the confirmations the
// user gives are the same for both transports.
package slottools

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"agentum/internal/agentlog"
	"agentum/internal/core"
	"agentum/internal/orchestr"
	"agentum/internal/tools/builtin"
	"agentum/internal/workspace"
	sshfs "agentum/internal/workspace/ssh"
)

// ConnectTimeout bounds the connection a /connect check opens.
const ConnectTimeout = 30 * time.Second

// Options are the settings the slot tools are built from.
type Options struct {
	// Pool holds the tools of the run workspace; a slot that names no workspace
	// of its own shares it. May be nil, which means the run has no tools.
	Pool *core.ToolRegistry
	// Demo registers the echo tool next to the workspace tools of every slot.
	Demo bool
	// Approve asks the user before a command runs; nil means no command runs,
	// exactly as in the run workspace.
	Approve func(command string) (bool, error)
	// Journal, when set, receives the diffs of the file tools of the slot's
	// own workspace under the slot's role label.
	Journal *agentlog.Journal
	// Password asks for the SSH password of the account. It is only ever called
	// from an interactive prompt; nil means a key or the ssh agent only.
	Password func() (string, error)
	// SSH carries the connection defaults shared by every slot: timeouts and the
	// known_hosts files.
	SSH sshfs.Config
}

// Builder builds the tool registry of one slot, for orchestr.Options.NewSlotTools.
type Builder struct {
	opts  Options
	mu    sync.Mutex
	opens []*sshfs.Workspace
}

// New returns the builder of the slot tools.
func New(opts Options) *Builder { return &Builder{opts: opts} }

// Options returns the settings the builder was made with, so the /connect check
// of the command line uses exactly the same connection defaults.
func (b *Builder) Options() Options { return b.opts }

// Tools returns the function orchestr.Options.NewSlotTools takes.
func (b *Builder) Tools() func(orchestr.SlotSpec) (*core.ToolRegistry, error) {
	return func(spec orchestr.SlotSpec) (*core.ToolRegistry, error) {
		return b.build(spec)
	}
}

// build assembles the registry of one slot.
func (b *Builder) build(spec orchestr.SlotSpec) (*core.ToolRegistry, error) {
	ws := spec.Workspace
	// A slot that names no workspace of its own shares the tools of the run.
	if ws.UsesRunWorkspace() {
		return b.shared(), nil
	}
	tools := core.NewToolRegistry()
	if b.opts.Demo {
		if err := tools.Register(builtin.NewEcho()); err != nil {
			return nil, err
		}
	}
	if ws.IsSSH() {
		remote, err := b.openSSH(context.Background(), ws)
		if err != nil {
			return nil, err
		}
		b.remember(remote)
		return b.register(tools, remote, spec.Tools, spec.Role)
	}
	local, err := workspace.NewLocalFS(ws.Root)
	if err != nil {
		return nil, fmt.Errorf("рабочая область %s: %w", ws.Root, err)
	}
	return b.register(tools, local, spec.Tools, spec.Role)
}

// shared returns the registry of the run workspace, or an empty one when the run
// has no workspace.
func (b *Builder) shared() *core.ToolRegistry {
	if b.opts.Pool == nil {
		return core.NewToolRegistry()
	}
	return b.opts.Pool
}

// register adds the workspace tools to the registry. When the specification
// names tools, only those are kept, so a slot never gets a tool it was not
// given. The role labels the file diffs of the slot's own journal.
func (b *Builder) register(tools *core.ToolRegistry, ws workspace.Workspace, wanted []string, role string) (*core.ToolRegistry, error) {
	for _, tool := range builtin.NewTools(ws, b.opts.Approve, builtin.WithJournal(b.opts.Journal, role)) {
		if err := tools.Register(tool); err != nil {
			return nil, err
		}
	}
	if len(wanted) == 0 {
		return tools, nil
	}
	available := make(map[string]bool, len(tools.Names()))
	for _, name := range tools.Names() {
		available[name] = true
	}
	var missing []string
	for _, name := range wanted {
		if !available[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("нет инструмента %s в этой рабочей области", strings.Join(missing, ", "))
	}
	kept := core.NewToolRegistry()
	for _, name := range wanted {
		tool, _ := tools.Get(name)
		if err := kept.Register(tool); err != nil {
			return nil, err
		}
	}
	return kept, nil
}

// openSSH connects to the host the specification names.
func (b *Builder) openSSH(ctx context.Context, spec orchestr.WorkspaceSpec) (*sshfs.Workspace, error) {
	cfg, err := Config(spec, b.opts)
	if err != nil {
		return nil, err
	}
	ws, err := sshfs.Open(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("рабочая область %s: %w", spec.String(), err)
	}
	return ws, nil
}

// remember keeps the connection so it can be closed when the run ends.
func (b *Builder) remember(ws *sshfs.Workspace) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.opens = append(b.opens, ws)
}

// Close closes every connection the builder opened.
func (b *Builder) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	var first error
	for _, ws := range b.opens {
		if err := ws.Close(); err != nil && first == nil {
			first = err
		}
	}
	b.opens = nil
	return first
}

// Config turns one workspace specification into connection settings: the
// defaults of Options.SSH with the slot's own values on top.
func Config(spec orchestr.WorkspaceSpec, opts Options) (sshfs.Config, error) {
	cfg := opts.SSH
	cfg.Host, cfg.User, cfg.KeyPath, cfg.Root = spec.Host, spec.User, spec.KeyPath, spec.Root
	cfg.Password = opts.Password
	if spec.ConnectTimeoutSeconds < 0 {
		return cfg, errors.New("connectTimeoutSeconds must not be negative")
	}
	if spec.ConnectTimeoutSeconds > 0 {
		cfg.ConnectTimeout = time.Duration(spec.ConnectTimeoutSeconds) * time.Second
	}
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// Connect checks one workspace and returns what the connection looks like: it
// answers the /connect command of the command line. An empty role means the
// first slot of the project that names a workspace of its own.
func Connect(ctx context.Context, project *orchestr.Project, role string, opts Options) (string, sshfs.Report, error) {
	spec, err := WorkspaceOf(project, role)
	if err != nil {
		return "", sshfs.Report{}, err
	}
	if !spec.IsSSH() {
		root := spec.Root
		if root == "" {
			root = "."
		}
		return spec.String(), sshfs.Report{Target: "локально", Root: root, Commands: "ok", Sandbox: "локальная рабочая область"}, nil
	}
	cfg, err := Config(spec, opts)
	if err != nil {
		return spec.String(), sshfs.Report{}, err
	}
	ws, err := sshfs.Open(ctx, cfg)
	if err != nil {
		return spec.String(), sshfs.Report{}, err
	}
	defer ws.Close()
	return spec.String(), ws.Diagnostics(ctx), nil
}

// WorkspaceOf returns the workspace specification of one slot, or of the first
// slot that names a workspace of its own when role is empty.
func WorkspaceOf(project *orchestr.Project, role string) (orchestr.WorkspaceSpec, error) {
	if project == nil {
		return orchestr.WorkspaceSpec{}, errors.New("проект не запущен")
	}
	roles := project.Roles()
	if role != "" {
		slot, ok := project.Slot(role)
		if !ok {
			return orchestr.WorkspaceSpec{}, fmt.Errorf("нет слота «%s»; есть: %s", role, strings.Join(roles, ", "))
		}
		return slot.Workspace(), nil
	}
	sort.Strings(roles)
	for _, name := range roles {
		slot, ok := project.Slot(name)
		if !ok {
			continue
		}
		if spec := slot.Workspace(); !spec.UsesRunWorkspace() {
			return spec, nil
		}
	}
	if len(roles) > 0 {
		if slot, ok := project.Slot(roles[0]); ok {
			return slot.Workspace(), nil
		}
	}
	return orchestr.WorkspaceSpec{}, errors.New("в проекте нет слотов")
}
