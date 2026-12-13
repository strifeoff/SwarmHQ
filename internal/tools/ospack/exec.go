package ospack

// This file runs the real commands: one process per operation, its output
// capped, its whole life bounded by a timeout.

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// maxExecOutput bounds how much of a command's output is kept, like the
// run_command tool of the workspace.
const maxExecOutput = 64 << 10

// osExecer starts real processes.
type osExecer struct{}

// Run starts the command, waits for it with a timeout, and reports its output.
// A non-zero exit code is reported as output, not as an error, so the model can
// read what the command said; only a command that could not start or that was
// stopped by the timeout is an error.
func (osExecer) Run(ctx context.Context, name string, args []string, timeout time.Duration) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, name, args...)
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
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return "", fmt.Errorf("не удалось запустить %s: %w", name, err)
	}
	if err != nil {
		return fmt.Sprintf("код выхода: %d\n%s", exit.ExitCode(), out.text()), nil
	}
	return out.text(), nil
}

// limitedBuffer collects command output up to a fixed size, dropping the rest.
// Writes are serialised: a stopped command may still have output in flight when
// the tool reports the result.
type limitedBuffer struct {
	mu   sync.Mutex
	data []byte
	full bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	room := maxExecOutput - len(b.data)
	if room > 0 {
		if len(p) > room {
			b.data = append(b.data, p[:room]...)
			b.full = true
			return len(p), nil
		}
		b.data = append(b.data, p...)
	} else {
		b.full = true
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
	if b.full {
		out += "\n… вывод обрезан"
	}
	return out
}
