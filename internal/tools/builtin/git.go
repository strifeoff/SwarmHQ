package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"agentum/internal/core"
	"agentum/internal/workspace"
)

// DefaultGitTimeout bounds one git command: the same default as run_command.
const DefaultGitTimeout = 60 * time.Second

// gitReadOnly lists the git subcommands that never change the repository or
// the index, so they run without a confirmation. Everything else — add,
// commit, checkout, push and the rest — waits for the Approve callback, and
// the command shown in the dialog is the full "git …" line.
var gitReadOnly = map[string]bool{
	"status":     true,
	"diff":       true,
	"log":        true,
	"show":       true,
	"blame":      true,
	"ls-files":   true,
	"rev-parse":  true,
	"shortlog":   true,
	"describe":   true,
	"rev-list":   true,
	"cat-file":   true,
	"merge-base": true,
}

// gitTool runs git commands in the workspace root without a shell: the
// arguments are split apart and handed to git directly, so the model cannot
// smuggle a shell command into a "git" call.
type gitTool struct {
	ws      workspace.Workspace
	approve Approve
}

// NewGit creates the git tool. A nil approve disables the write subcommands:
// they then report that confirmation is unavailable, while the read-only
// ones keep working.
func NewGit(ws workspace.Workspace, approve Approve) core.Tool {
	return &gitTool{ws: ws, approve: approve}
}

func (*gitTool) Name() string { return "git" }

func (*gitTool) Description() string {
	return "Выполнить команду git из корня рабочей области. Команды только для чтения (status, diff, log, show, blame, ls-files, rev-parse, shortlog, describe, rev-list, cat-file, merge-base) выполняются сразу; остальные (add, commit, checkout, push и другие) — только после подтверждения пользователем. Аргументы: command — строка после слова git, например \"status\" или \"commit -m 'сообщение'\"; timeout_seconds — лимит времени в секундах (по умолчанию 60)."
}

func (*gitTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"command":         map[string]any{"type": "string", "description": "команда git без слова git в начале"},
			"timeout_seconds": map[string]any{"type": "integer", "description": "лимит времени в секундах (по умолчанию 60, максимум 600)"},
		},
		"required": []string{"command"},
	}
}

func (t *gitTool) Run(ctx context.Context, args json.RawMessage) (string, error) {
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
	// The tool runs git directly in the workspace root; a remote workspace
	// has no local git tree, and run_command is the way there.
	if _, remote := t.ws.(workspace.Runner); remote {
		return "", errors.New("git в удалённой рабочей области недоступен: используйте run_command")
	}
	rooter, ok := t.ws.(workspace.Rootier)
	if !ok {
		return "", errors.New("рабочая область не задаёт каталог для запуска git")
	}
	argv, err := splitArgs(command)
	if err != nil {
		return "", err
	}
	if len(argv) == 0 {
		return "", fmt.Errorf("пустая команда")
	}
	timeout := DefaultGitTimeout
	if input.TimeoutSeconds > 0 {
		timeout = time.Duration(input.TimeoutSeconds) * time.Second
		if timeout > 10*time.Minute {
			timeout = 10 * time.Minute
		}
	}
	if !gitReadOnly[argv[0]] {
		if t.approve == nil {
			return "", fmt.Errorf("команда git %q меняет репозиторий, а подтверждение пользователя недоступно: выполните её через run_command", argv[0])
		}
		approved, err := t.approve("git " + command)
		if err != nil {
			return "", fmt.Errorf("подтверждение команды: %w", err)
		}
		if !approved {
			return fmt.Sprintf("пользователь не подтвердил запуск команды: git %s", command), nil
		}
	}
	return runGit(ctx, rooter.Root(), argv, timeout)
}

// runGit runs git with the given arguments in dir and reports the exit code
// like run_command does: a non-zero code is output, not a tool failure.
func runGit(ctx context.Context, dir string, argv []string, timeout time.Duration) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "git", argv...)
	cmd.Dir = dir
	var out limitedBuffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if runCtx.Err() != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("git не завершился за %s и был остановлен", timeout)
		}
		return "", runCtx.Err()
	}
	code := 0
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		if errors.Is(err, exec.ErrNotFound) || strings.Contains(err.Error(), "not found") {
			return "", errors.New("git не найден в PATH")
		}
		return "", fmt.Errorf("не удалось запустить git: %w", err)
	}
	if err != nil {
		code = exit.ExitCode()
	}
	return fmt.Sprintf("код выхода: %d\n%s", code, out.text()), nil
}

// splitArgs splits a command line into arguments, honouring single and
// double quotes: "commit -m 'сообщение'" becomes three arguments. Backslash
// escapes are not supported; a command that needs them belongs to run_command.
func splitArgs(command string) ([]string, error) {
	var args []string
	var cur strings.Builder
	quote := byte(0)
	started := false
	flush := func() {
		if started {
			args = append(args, cur.String())
			cur.Reset()
			started = false
		}
	}
	for i := 0; i < len(command); i++ {
		c := command[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
				continue
			}
			cur.WriteByte(c)
		case c == '\'' || c == '"':
			quote = c
			started = true
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			flush()
		default:
			cur.WriteByte(c)
			started = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("незакрытая кавычка в команде")
	}
	flush()
	return args, nil
}
