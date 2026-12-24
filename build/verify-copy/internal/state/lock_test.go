package state

// This file checks the contour lock: a directory held by a living process
// refuses a second writer, a lock left by a dead process is reused, and Close
// releases the lock for the next run.

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// deadPID starts and reaps a trivial process, returning a PID that no process
// holds any more.
func deadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("/bin/true")
	if err := cmd.Run(); err != nil {
		t.Skipf("cannot spawn a helper process: %v", err)
	}
	return cmd.Process.Pid
}

// TestPidAlive checks the liveness probe of the lock.
func TestPidAlive(t *testing.T) {
	if !pidAlive(os.Getpid()) {
		t.Error("this own process was reported dead")
	}
	if pidAlive(0) || pidAlive(-1) {
		t.Error("a nonsensical PID was reported alive")
	}
	if pidAlive(deadPID(t)) {
		t.Error("a reaped process was reported alive")
	}
}

// TestJournalLockBusy checks that a second writer of a directory held by a
// living process is refused with the clear "contour already running" error.
func TestJournalLockBusy(t *testing.T) {
	dir := t.TempDir()
	first, err := OpenJournalWriter(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	_, err = OpenJournalWriter(dir, 0)
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("the second writer: err = %v, want ErrBusy", err)
	}
	if !strings.Contains(err.Error(), "контур уже запущен") {
		t.Errorf("the error does not say the contour is running: %v", err)
	}
	// The lock file holds the PID of the holder.
	data, err := os.ReadFile(LockPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(data)) != strconv.Itoa(os.Getpid()) {
		t.Errorf("the lock file does not hold the holder PID: %q", data)
	}
}

// TestJournalLockStale checks that a lock left by a dead process is reused,
// and that Close releases the lock for the next run.
func TestJournalLockStale(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	dead := deadPID(t)
	if err := os.WriteFile(LockPath(dir), []byte(strconv.Itoa(dead)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writer, err := OpenJournalWriter(dir, 0)
	if err != nil {
		t.Fatalf("the stale lock was not reused: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(LockPath(dir)); !os.IsNotExist(err) {
		t.Errorf("the lock file survived Close: %v", err)
	}
	// A lock without a readable PID counts as stale too.
	if err := os.WriteFile(LockPath(dir), []byte("не число"), 0o644); err != nil {
		t.Fatal(err)
	}
	writer, err = OpenJournalWriter(dir, 0)
	if err != nil {
		t.Fatalf("a garbage lock was not reused: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, LockName)); !os.IsNotExist(err) {
		t.Errorf("the reused lock file survived Close: %v", err)
	}
}
