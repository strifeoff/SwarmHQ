package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"agentum/internal/core"
	"agentum/internal/workspace"
)

// Limits of run_command: the default and maximum timeout, and how much
// output is kept.
const (
	DefaultRunTimeout = 60 * time.Second
	MaxRunTimeout     = 10 * time.Minute
	maxRunOutput      = 64 << 10
)

// runCommand executes a shell command in the workspace root, but only after
// the Approve callback allows it.
type runCommand struct {
	ws      workspace.Workspace
	approve Approve
	timeout time.Duration
}

// NewRunCommand creates the run_command tool. A non-positive timeout falls
// back to DefaultRunTimeout. A nil approve disables the tool: it then reports
// that confirmation is unavailable instead of running anything.
func NewRunCommand(ws workspace.Workspace, approve Approve, timeout time.Duration) core.Tool {
	if timeout <= 0 {
		timeout = DefaultRunTimeout
	}
	return &runCommand{ws: ws, approve: approve, timeout: timeout}
}

func (*runCommand) Name() string { return "run_command" }

func (*runCommand) Description() string {
	return "Выполнить команду в командной оболочке из корня рабочей области (только после подтверждения пользователем). Аргументы: command — строка команды; timeout_seconds — лимит времени (по умолчанию 60)."
}

func (*runCommand) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"command":         map[string]any{"type": "string", "description": "команда для выполнения"},
			"timeout_seconds": map[string]any{"type": "integer", "description": "лимит времени в секундах (по умолчанию 60)"},
		},
		"required": []string{"command"},
	}
}

func (t *runCommand) Run(ctx context.Context, args json.RawMessage) (string, error) {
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
	// A workspace either runs the command itself (a remote workspace runs it on
	// its own host) or only names the directory the local shell starts in.
	runner, runsHere := t.ws.(workspace.Runner)
	_, namesDir := t.ws.(workspace.Rootier)
	if !runsHere && !namesDir {
		return "", errors.New("рабочая область не задаёт каталог для запуска команд")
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
	timeout := t.timeout
	if input.TimeoutSeconds > 0 {
		timeout = time.Duration(input.TimeoutSeconds) * time.Second
		if timeout > MaxRunTimeout {
			timeout = MaxRunTimeout
		}
	}
	if runsHere {
		return runWorkspaceCommand(ctx, runner, command, timeout)
	}
	rooter, _ := t.ws.(workspace.Rootier)
	return runShell(ctx, rooter.Root(), command, timeout)
}

// runWorkspaceCommand runs the command on the host the workspace lives on and
// reports it like a local command, so both transports look the same to the
// model and to the user.
func runWorkspaceCommand(ctx context.Context, runner workspace.Runner, command string, timeout time.Duration) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var out limitedBuffer
	code, err := runner.Run(runCtx, command, &out)
	if runCtx.Err() != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("команда не завершилась за %s и была остановлена", timeout)
		}
		return "", runCtx.Err()
	}
	if err != nil {
		return "", fmt.Errorf("не удалось выполнить команду: %w", err)
	}
	return fmt.Sprintf("код выхода: %d\n%s", code, out.text()), nil
}

// runShell runs the command through the platform shell and collects its
// output. A non-zero exit code is reported as output, not as a tool failure.
func runShell(ctx context.Context, dir, command string, timeout time.Duration) (string, error) {
	name, shellArgs := shellCommand(command)
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, name, shellArgs...)
	cmd.Dir = dir
	var out limitedBuffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if runCtx.Err() != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("команда не завершилась за %s и была остановлена", timeout)
		}
		return "", runCtx.Err()
	}
	code := 0
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return "", fmt.Errorf("не удалось запустить команду: %w", err)
	}
	if err != nil {
		code = exit.ExitCode()
	}
	return fmt.Sprintf("код выхода: %d\n%s", code, out.text()), nil
}

// shellCommand maps a command line to the platform shell that runs it.
func shellCommand(command string) (string, []string) {
	if runtime.GOOS == "windows" {
		return "cmd.exe", []string{"/C", command}
	}
	return "sh", []string{"-c", command}
}

// limitedBuffer collects command output, keeping the most recent bytes: the
// build and test output ends with the error that matters, so the head is
// dropped first and the dropped size is reported. Writes are serialised: a
// command that was stopped may still have output in flight when the tool
// reports the result.
type limitedBuffer struct {
	mu      sync.Mutex
	data    []byte
	dropped int64
}

// Write appends p, dropping the oldest bytes beyond the limit.
func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = append(b.data, p...)
	if over := len(b.data) - maxRunOutput; over > 0 {
		b.data = b.data[over:]
		b.dropped += int64(over)
	}
	return len(p), nil
}

func (b *limitedBuffer) text() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := strings.TrimRight(string(b.data), "\n")
	if out == "" {
		return "(без вывода)"
	}
	if b.dropped > 0 {
		out = fmt.Sprintf("… пропущено %d байт начала вывода; показан хвост\n%s", b.dropped, out)
	}
	return out
}
