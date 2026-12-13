package ospack

// This file implements the script tools: run_applescript on macOS,
// run_powershell on Windows, run_shell_script on Linux. Every script runs
// behind a confirmation and a timeout; on a platform that does not carry the
// language, the tool answers with a clear message and a journal event.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// scriptKinds maps a tool to the platform support constant and the label the
// confirmations and errors use.
var scriptKinds = map[string]struct {
	tool      string
	label     string
	supported bool
}{
	"applescript": {"run_applescript", "AppleScript", hasApplescript},
	"powershell":  {"run_powershell", "PowerShell", hasPowerShell},
	"shell":       {"run_shell_script", "командная оболочка", hasShellScript},
}

// runScript runs one script in the platform language.
type runScript struct {
	pack
	kind     string
	toolName string
}

func (t *runScript) Name() string { return t.toolName }

func (t *runScript) Description() string {
	label := scriptKinds[t.kind].label
	return fmt.Sprintf("Выполнить скрипт (%s) после подтверждения пользователем. Аргументы: script — текст скрипта; timeout_seconds — лимит времени (по умолчанию 60).", label)
}

func (t *runScript) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"script":          map[string]any{"type": "string", "description": "текст скрипта"},
			"timeout_seconds": map[string]any{"type": "integer", "description": "лимит времени в секундах (по умолчанию 60)"},
		},
		"required": []string{"script"},
	}
}

func (t *runScript) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Script         string `json:"script"`
		TimeoutSeconds int    `json:"timeout_seconds"`
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	script := input.Script
	if script == "" {
		return "", errors.New("не передан аргумент script")
	}
	info := scriptKinds[t.kind]
	if !info.supported {
		t.missing(t.toolName, info.label+" недоступен на этой платформе")
		return "", fmt.Errorf("инструмент %s доступен только на платформе с %s", t.toolName, info.label)
	}
	approved, err := t.confirm(fmt.Sprintf("Выполнить %s: %s", info.label, clip(script, 300)))
	if err != nil {
		t.op(t.toolName, script, "error")
		return "", fmt.Errorf("подтверждение: %w", err)
	}
	if !approved {
		t.op(t.toolName, script, "denied")
		return fmt.Sprintf("пользователь не подтвердил запуск скрипта (%s)", info.label), nil
	}
	name, cmdArgs, ok := scriptArgs(t.kind, script)
	if !ok {
		t.missing(t.toolName, info.label+" недоступен на этой платформе")
		return "", fmt.Errorf("инструмент %s доступен только на платформе с %s", t.toolName, info.label)
	}
	if _, err := t.opts.LookPath(name); err != nil {
		t.missing(t.toolName, name+" не найден в системе")
		return "", fmt.Errorf("интерпретатор (%s) не найден: %w", name, err)
	}
	out, err := t.opts.Exec.Run(ctx, name, cmdArgs, t.timeoutFor(input.TimeoutSeconds))
	if err != nil {
		t.op(t.toolName, script, "error")
		return "", err
	}
	t.op(t.toolName, script, "done")
	return fmt.Sprintf("скрипт (%s) выполнен:\n%s", info.label, out), nil
}

// decode unmarshals tool arguments into v, reporting a readable error.
func decode(v any, args json.RawMessage) error {
	if err := json.Unmarshal(args, v); err != nil {
		return fmt.Errorf("не разобраны аргументы: %w", err)
	}
	return nil
}
