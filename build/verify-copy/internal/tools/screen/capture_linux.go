//go:build linux

package screen

// This file captures the screen on Linux. It tries the tools a desktop
// usually has — grim (Wayland), scrot or import (ImageMagick, X11) — and
// answers with a clear error when none is installed.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// platformCapture writes one PNG with the first capture tool the system has.
func platformCapture(ctx context.Context, timeout time.Duration) ([]byte, error) {
	for _, tool := range []struct{ name, flag string }{
		{"grim", ""},
		{"scrot", ""},
		{"import", "-window root"},
	} {
		path, err := exec.LookPath(tool.name)
		if err != nil {
			continue
		}
		return captureWith(ctx, timeout, path, tool.name, tool.flag)
	}
	return nil, errors.New("на этой системе нет средства снимка экрана: установите grim (Wayland) или scrot / imagemagick (X11)")
}

// captureWith runs one capture tool writing a PNG into a temporary file.
func captureWith(ctx context.Context, timeout time.Duration, path, name, flag string) ([]byte, error) {
	tmp, err := os.CreateTemp("", "agentum-screen-*.png")
	if err != nil {
		return nil, fmt.Errorf("временный файл снимка: %w", err)
	}
	file := tmp.Name()
	tmp.Close()
	defer os.Remove(file)
	args := []string{file}
	if flag != "" {
		args = append([]string{flag}, file)
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, path, args...)
	if err := cmd.Run(); err != nil {
		if runCtx.Err() != nil {
			return nil, fmt.Errorf("%s не завершился за %s", name, timeout)
		}
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("чтение снимка %s: %w", filepath.Base(file), err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("%s вернул пустой снимок", name)
	}
	return data, nil
}
