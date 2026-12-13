//go:build darwin

package screen

// This file captures the screen on macOS through "screencapture", the system
// tool that ships with every Mac.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// platformCapture writes one PNG of the main display with screencapture.
func platformCapture(ctx context.Context, timeout time.Duration) ([]byte, error) {
	path, err := os.CreateTemp("", "agentum-screen-*.png")
	if err != nil {
		return nil, fmt.Errorf("временный файл снимка: %w", err)
	}
	name := path.Name()
	path.Close()
	defer os.Remove(name)
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "screencapture", "-x", "-t", "png", name)
	if err := cmd.Run(); err != nil {
		if runCtx.Err() != nil {
			return nil, fmt.Errorf("снимок экрана не завершился за %s", timeout)
		}
		return nil, fmt.Errorf("screencapture: %w", err)
	}
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("чтение снимка %s: %w", filepath.Base(name), err)
	}
	if len(data) == 0 {
		return nil, errors.New("screencapture вернул пустой снимок")
	}
	return data, nil
}
