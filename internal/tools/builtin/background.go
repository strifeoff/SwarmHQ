package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"agentum/internal/core"
	"agentum/internal/workspace"
)

// Limits of the background commands: the default and maximum lifetime, how
// much output one process keeps, and how many finished processes are tracked
// before the oldest ones are forgotten.
const (
	DefaultBgTimeout = 30 * time.Minute
	MaxBgTimeout     = 24 * time.Hour
	maxBgOutput      = 256 << 10
	maxBgTracked     = 32
)

// bgRing collects the output of one background process, keeping the most
// recent bytes and the last lines for command_output.
type bgRing struct {
	mu   sync.Mutex
	data []byte
}

func (b *bgRing) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = append(b.data, p...)
	if over := len(b.data) - maxBgOutput; over > 0 {
		b.data = b.data[over:]
	}
	return len(p), nil
}

// tail returns the last n lines of the collected output.
func (b *bgRing) tail(n int) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	text := strings.TrimRight(string(b.data), "\n")
	if text == "" {
		return "(без вывода)"
	}
	if n <= 0 {
		return text
	}
	lines := strings.Split(text, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// bgProc is one tracked background process.
type bgProc struct {
	id      string
	command string
	cancel  context.CancelFunc

	mu      sync.Mutex
	ring    *bgRing
	done    bool
	code    int
	stopped bool
}

func (p *bgProc) finish(code int) {
	p.mu.Lock()
	p.done = true
	p.code = code
	p.mu.Unlock()
}

// state reports the Russian status line of the process.
func (p *bgProc) state() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case p.stopped && !p.done:
		return "остановлена пользователем"
	case p.done && p.stopped:
		return "остановлена пользователем (код выхода %d)"
	case p.done:
		return fmt.Sprintf("завершилась, код выхода %d", p.code)
	default:
		return "выполняется"
	}
}

// stop kills the process; it reports false when the process had already
// finished on its own.
func (p *bgProc) stop() bool {
	p.mu.Lock()
	if p.done {
		p.mu.Unlock()
		return false
	}
	p.stopped = true
	cancel := p.cancel
	p.mu.Unlock()
	cancel()
	return true
}

// bgManager tracks the background processes of one run, keyed by id. The
// processes are children of this program: their output lives in memory only,
// nothing is written to disk.
type bgManager struct {
	mu    sync.Mutex
	seq   int
	procs map[string]*bgProc
	order []string
	dir   string
}

func newBGManager(dir string) *bgManager {
	return &bgManager{procs: make(map[string]*bgProc), dir: dir}
}

// start launches the command and returns the tracked process.
func (m *bgManager) start(command string, timeout time.Duration) (*bgProc, error) {
	name, shellArgs := shellCommand(command)
	runCtx, cancel := context.WithTimeout(context.Background(), timeout)
	cmd := exec.CommandContext(runCtx, name, shellArgs...)
	cmd.Dir = m.dir
	m.mu.Lock()
	m.seq++
	id := fmt.Sprintf("bg%d", m.seq)
	p := &bgProc{id: id, command: command, cancel: cancel, ring: &bgRing{}}
	cmd.Stdout = p.ring
	cmd.Stderr = p.ring
	m.procs[id] = p
	m.order = append(m.order, id)
	m.evictLocked()
	m.mu.Unlock()

	if err := cmd.Start(); err != nil {
		cancel()
		m.mu.Lock()
		delete(m.procs, id)
		m.mu.Unlock()
		return nil, fmt.Errorf("не удалось запустить команду: %w", err)
	}
	go func() {
		err := cmd.Wait()
		code := 0
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			code = -1
		}
		if err != nil && exit != nil {
			code = exit.ExitCode()
		}
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) && !p.isStopped() {
			code = -1
		}
		p.finish(code)
	}()
	return p, nil
}

func (p *bgProc) isStopped() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stopped
}

// evictLocked forgets the oldest finished processes beyond the tracked limit.
func (m *bgManager) evictLocked() {
	for len(m.order) > maxBgTracked {
		oldest := m.order[0]
		if p, ok := m.procs[oldest]; ok && !p.isDone() {
			return // the oldest is still running; keep it and stop evicting
		}
		m.order = m.order[1:]
		delete(m.procs, oldest)
	}
}

func (p *bgProc) isDone() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.done
}

// get returns the tracked process by id.
func (m *bgManager) get(id string) (*bgProc, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.procs[id]
	return p, ok
}

// NewBackgroundTools returns the tools of the background commands sharing one
// process manager: run_background starts a command without waiting for it,
// command_output reads the tail of its output, and command_stop kills it.
// The commands run in the workspace root through the platform shell and wait
// for the Approve callback, exactly like run_command. A nil approve disables
// all three.
func NewBackgroundTools(ws workspace.Workspace, approve Approve) []core.Tool {
	// A remote workspace has no local process to track, and a workspace that
	// names no directory has nowhere to run: the tools report that they are
	// unavailable instead of failing deep inside.
	rooter, ok := ws.(workspace.Rootier)
	if _, remote := ws.(workspace.Runner); remote || !ok {
		return []core.Tool{
			&bgUnavailable{name: "run_background"},
			&bgUnavailable{name: "command_output"},
			&bgUnavailable{name: "command_stop"},
		}
	}
	mgr := newBGManager(rooter.Root())
	return []core.Tool{
		&runBackground{mgr: mgr, approve: approve},
		&commandOutput{mgr: mgr},
		&commandStop{mgr: mgr},
	}
}

// bgUnavailable is the background tool of a run that cannot track processes.
type bgUnavailable struct{ name string }

func (t *bgUnavailable) Name() string { return t.name }
func (t *bgUnavailable) Description() string {
	return "Фоновые команды недоступны в этой рабочей области."
}
func (t *bgUnavailable) Parameters() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{}}
}
func (t *bgUnavailable) Run(context.Context, json.RawMessage) (string, error) {
	return "", fmt.Errorf("фоновые команды недоступны в этой рабочей области")
}

// runBackground starts a command in the background and returns its id at
// once; command_output reads its output and command_stop kills it.
type runBackground struct {
	mgr     *bgManager
	approve Approve
}

func (*runBackground) Name() string { return "run_background" }

func (*runBackground) Description() string {
	return "Запустить команду в фоне, не дожидаясь завершения (подходит для сборки, тестов, dev-сервера). Команда выполняется из корня рабочей области и требует подтверждения пользователя. Аргументы: command — строка команды; timeout_seconds — лимит времени (по умолчанию 1800, максимум 86400). Результат — идентификатор bgN; вывод читается командой command_output, остановка — command_stop."
}

func (*runBackground) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"command":         map[string]any{"type": "string", "description": "строка команды"},
			"timeout_seconds": map[string]any{"type": "integer", "description": "лимит времени в секундах (по умолчанию 1800)"},
		},
		"required": []string{"command"},
	}
}

func (t *runBackground) Run(ctx context.Context, args json.RawMessage) (string, error) {
	if ctxDone(ctx) {
		return "", ctx.Err()
	}
	var input struct {
		Command        string `json:"command"`
		TimeoutSeconds int    `json:"timeout_seconds"`
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	command := strings.TrimSpace(input.Command)
	if command == "" {
		return "", fmt.Errorf("не передан аргумент command")
	}
	if t.approve == nil {
		return "", errors.New("запуск команд отключён: подтверждение пользователя недоступно")
	}
	approved, err := t.approve(command)
	if err != nil {
		return "", fmt.Errorf("подтверждение команды: %w", err)
	}
	if !approved {
		return fmt.Sprintf("пользователь не подтвердил запуск команды: %s", command), nil
	}
	timeout := DefaultBgTimeout
	if input.TimeoutSeconds > 0 {
		timeout = time.Duration(input.TimeoutSeconds) * time.Second
		if timeout > MaxBgTimeout {
			timeout = MaxBgTimeout
		}
	}
	p, err := t.mgr.start(command, timeout)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("команда запущена в фоне: %s\nидентификатор: %s\nвывод: command_output с аргументом id=%s; остановка: command_stop", command, p.id, p.id), nil
}

// commandOutput reports the state and the output tail of one background
// process.
type commandOutput struct{ mgr *bgManager }

func (*commandOutput) Name() string { return "command_output" }

func (*commandOutput) Description() string {
	return "Прочитать состояние и хвост вывода фоновой команды. Аргументы: id — идентификатор, данный run_background; tail_lines — сколько последних строк показать (по умолчанию 200)."
}

func (*commandOutput) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":         map[string]any{"type": "string", "description": "идентификатор фоновой команды"},
			"tail_lines": map[string]any{"type": "integer", "description": "число последних строк вывода (по умолчанию 200)"},
		},
		"required": []string{"id"},
	}
}

func (t *commandOutput) Run(ctx context.Context, args json.RawMessage) (string, error) {
	if ctxDone(ctx) {
		return "", ctx.Err()
	}
	var input struct {
		ID        string `json:"id"`
		TailLines int    `json:"tail_lines"`
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	id := strings.TrimSpace(input.ID)
	if id == "" {
		return "", fmt.Errorf("не передан аргумент id")
	}
	p, ok := t.mgr.get(id)
	if !ok {
		return "", fmt.Errorf("нет фоновой команды %s", id)
	}
	if input.TailLines <= 0 {
		input.TailLines = 200
	}
	return fmt.Sprintf("%s: %s\n%s", id, p.state(), p.ring.tail(input.TailLines)), nil
}

// commandStop kills one background process.
type commandStop struct{ mgr *bgManager }

func (*commandStop) Name() string { return "command_stop" }

func (*commandStop) Description() string {
	return "Остановить фоновую команду. Аргумент: id — идентификатор, данный run_background."
}

func (*commandStop) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id": map[string]any{"type": "string", "description": "идентификатор фоновой команды"},
		},
		"required": []string{"id"},
	}
}

func (t *commandStop) Run(ctx context.Context, args json.RawMessage) (string, error) {
	if ctxDone(ctx) {
		return "", ctx.Err()
	}
	var input struct {
		ID string `json:"id"`
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	id := strings.TrimSpace(input.ID)
	if id == "" {
		return "", fmt.Errorf("не передан аргумент id")
	}
	p, ok := t.mgr.get(id)
	if !ok {
		return "", fmt.Errorf("нет фоновой команды %s", id)
	}
	if !p.stop() {
		return fmt.Sprintf("команда %s уже завершена: %s", id, p.state()), nil
	}
	return fmt.Sprintf("команда %s остановлена", id), nil
}
