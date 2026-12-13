package state

// This file holds the contour lock: the lock file that keeps two processes of
// one contour from writing the same state directory. The lock carries the PID
// of the process that holds it, so a lock left by a dead process is recognized
// and reused, while a lock held by a living one refuses the second writer.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ErrBusy reports that a state directory is already held by a running
// process: the contour is started, and a second writer is refused.
var ErrBusy = errors.New("контур уже запущен")

// LockPath returns the lock file of the state directory dir.
func LockPath(dir string) string { return filepath.Join(dir, LockName) }

// lock is the claim one run holds on a state directory.
type lock struct {
	path string
	pid  int
}

// acquireLock claims dir: it creates the lock file holding the PID of this
// process. A lock left by a dead process (or one without a readable PID) is
// reused; a lock held by a living process is refused with ErrBusy.
func acquireLock(dir string) (lock, error) {
	path := LockPath(dir)
	pid := os.Getpid()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err == nil {
		_, err = fmt.Fprintf(f, "%d\n", pid)
		closeErr := f.Close()
		if err != nil {
			os.Remove(path)
			return lock{}, fmt.Errorf("state: write lock: %w", err)
		}
		if closeErr != nil {
			os.Remove(path)
			return lock{}, fmt.Errorf("state: close lock: %w", closeErr)
		}
		return lock{path: path, pid: pid}, nil
	}
	if !errors.Is(err, fs.ErrExist) {
		return lock{}, fmt.Errorf("state: open lock: %w", err)
	}
	// The directory is taken: reuse it only when the holder is gone.
	if data, readErr := os.ReadFile(path); readErr == nil {
		if holder, convErr := strconv.Atoi(strings.TrimSpace(string(data))); convErr == nil && pidAlive(holder) {
			return lock{}, fmt.Errorf("%w: каталог %s занят процессом %d", ErrBusy, dir, holder)
		}
	}
	f, err = os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return lock{}, fmt.Errorf("state: reuse lock: %w", err)
	}
	if _, err := fmt.Fprintf(f, "%d\n", pid); err != nil {
		f.Close()
		return lock{}, fmt.Errorf("state: write lock: %w", err)
	}
	if err := f.Close(); err != nil {
		return lock{}, fmt.Errorf("state: close lock: %w", err)
	}
	return lock{path: path, pid: pid}, nil
}

// release removes the lock file when it still holds this process, so a lock a
// newer process already claimed is left alone. It is safe on an empty lock.
func (l lock) release() {
	if l.path == "" {
		return
	}
	data, err := os.ReadFile(l.path)
	if err != nil {
		return // the file is already gone
	}
	if holder, convErr := strconv.Atoi(strings.TrimSpace(string(data))); convErr == nil && holder != l.pid {
		return // a newer process claimed the lock; it stays
	}
	_ = os.Remove(l.path)
}
