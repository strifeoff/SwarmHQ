package reaper

// This file runs the generated ReaScript projects: locally through the Python
// bridge, or on a remote host over SSH. A missing REAPER or interpreter is a
// clear tool error with a journal event, never a crash of the agent.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	sshfs "agentum/internal/workspace/ssh"
)

// runScript writes the generated project script and runs it through the
// bridge. It returns the combined output of the run.
func (p *Pack) runScript(ctx context.Context, tool, script string, timeout time.Duration) (string, error) {
	scriptPath, err := p.writeScript(script)
	if err != nil {
		p.missing(tool, err.Error())
		return "", err
	}
	if p.cfg.Host != "" {
		return p.runRemote(ctx, tool, scriptPath, timeout)
	}
	return p.runLocal(ctx, tool, scriptPath, timeout)
}

// writeScript saves the generated ReaScript and the bridge, and returns the
// path of the project script.
func (p *Pack) writeScript(script string) (string, error) {
	dir := p.scriptDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("каталог проектов REAPER %s: %w", dir, err)
	}
	path := filepath.Join(dir, "agentum_project.py")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		return "", fmt.Errorf("не удалось записать скрипт проекта: %w", err)
	}
	bridge, err := p.bridgePath()
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(bridge, []byte(bridgeScript), 0o600); err != nil {
		return "", fmt.Errorf("не удалось записать скриптовый мост: %w", err)
	}
	return path, nil
}

// scriptDir is where the generated project scripts live.
func (p *Pack) scriptDir() string { return filepath.Join(os.TempDir(), "agentum-reaper") }

// bridgePath is where the script bridge lives.
func (p *Pack) bridgePath() (string, error) {
	if p.cfg.Bridge != "" {
		return p.cfg.Bridge, nil
	}
	return filepath.Join(p.scriptDir(), bridgeName), nil
}

// runLocal starts REAPER with the bridge. A missing REAPER or interpreter
// answers with a clear message and a journal event.
func (p *Pack) runLocal(ctx context.Context, tool, scriptPath string, timeout time.Duration) (string, error) {
	if p.cfg.ReaBin == "" {
		p.missing(tool, "REAPER не настроен: укажите путь к REAPER в конфиге пака (reaBin)")
		return "", errors.New("REAPER не настроен: попросите пользователя указать путь к REAPER (reaBin) в конфиге пака")
	}
	if _, err := exec.LookPath(p.cfg.Python); err != nil {
		p.missing(tool, p.cfg.Python+" не найден")
		return "", fmt.Errorf("интерпретатор Python (%s) не найден: %w", p.cfg.Python, err)
	}
	bridge, err := p.bridgePath()
	if err != nil {
		return "", err
	}
	out, err := p.localRunner().Run(ctx, p.cfg.Python, []string{bridge, "--reaper", p.cfg.ReaBin, "--script", scriptPath}, timeout)
	if err != nil {
		p.op(tool, scriptPath, "error")
		return "", err
	}
	p.op(tool, scriptPath, "done")
	return out, nil
}

// runRemote runs the script on the SSH workspace named by Config.Host.
func (p *Pack) runRemote(ctx context.Context, tool, scriptPath string, timeout time.Duration) (string, error) {
	if p.cfg.ReaBin == "" {
		p.missing(tool, "REAPER не настроен: укажите путь к REAPER на удалённом хосте (reaBin)")
		return "", errors.New("REAPER не настроен: попросите пользователя указать путь к REAPER (reaBin) в конфиге пака")
	}
	ws, err := p.remoteWorkspace()
	if err != nil {
		p.missing(tool, err.Error())
		return "", err
	}
	command := fmt.Sprintf("%s %s", shellQuote(p.cfg.ReaBin), shellQuote(scriptPath))
	var out strings.Builder
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	code, err := ws.Run(runCtx, command, &out)
	if err != nil {
		p.op(tool, scriptPath, "error")
		return "", fmt.Errorf("удалённый запуск REAPER: %w", err)
	}
	text := strings.TrimRight(out.String(), "\n")
	if code != 0 {
		p.op(tool, scriptPath, "error")
		return fmt.Sprintf("REAPER вернул код %d:\n%s", code, text), nil
	}
	p.op(tool, scriptPath, "done")
	if text == "" {
		return "скрипт выполнен", nil
	}
	return text, nil
}

// remoteWorkspace opens (once) the SSH workspace of Config.Host.
func (p *Pack) remoteWorkspace() (*sshfs.Workspace, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.remote != nil {
		return p.remote, nil
	}
	cfg := p.cfg.SSH
	cfg.Host = p.cfg.Host
	ws, err := sshfs.Open(context.Background(), cfg)
	if err != nil {
		return nil, fmt.Errorf("подключение к %s: %w", p.cfg.Host, err)
	}
	p.remote = ws
	return ws, nil
}

// localRunner returns the command runner of the pack.
func (p *Pack) localRunner() Runner {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.runner == nil {
		p.runner = processRunner{}
	}
	return p.runner
}
