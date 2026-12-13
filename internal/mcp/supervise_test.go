package mcp

import (
	"context"
	"testing"
	"time"
)

// TestSupervisorRestartsAfterCrash checks that a server which dies is started
// again, so one crash does not cost the user their tools.
func TestSupervisorRestartsAfterCrash(t *testing.T) {
	client := newFakeClient(t, nil)
	defer client.Close()
	ctx := context.Background()

	if _, err := client.ListTools(ctx); err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	first := client.processID(t)

	// The server kills itself, which is what a crash looks like from here.
	if _, err := client.CallTool(ctx, "die", map[string]any{}); err != nil {
		// The call may fail because the process went away mid-request; what
		// matters is that the client notices and starts the server again.
		_ = err
	}
	// What proves the supervision is a new process with a spent restart, not the
	// state on the way: the gap between the death and the restart is short, and
	// watching for it would be a race.
	restored := waitFor(10*time.Second, func() bool {
		pid, ok := client.currentPID()
		return ok && client.Restarts() >= 1 && pid != first
	})
	if !restored {
		pid, _ := client.currentPID()
		t.Fatalf("сервер не восстановился: PID %d, перезапусков %d, состояние %v, ошибка %v",
			pid, client.Restarts(), client.State(), client.LastError())
	}
	// The restarted server answers again.
	result, err := client.CallTool(ctx, "echo", map[string]any{"text": "после падения"})
	if err != nil {
		t.Fatalf("вызов после перезапуска: %v", err)
	}
	if text, _ := renderResult(result); text != "эхо: после падения" {
		t.Fatalf("ответ = %q", text)
	}
}

// TestSupervisorGivesUpAfterLimit checks that a server which keeps dying is not
// restarted forever: the budget is spent and the server reports that it failed.
func TestSupervisorGivesUpAfterLimit(t *testing.T) {
	opts := serverOptions()
	opts.MaxRestarts = 1
	client := newFakeClientWithOptions(t, opts, map[string]string{"AGENTUM_MCP_FAKE_MODE": "crash-on-start"})
	defer client.Close()
	ctx := context.Background()

	// Every start dies before the handshake, so the client tries the budget and
	// then stops.
	for i := 0; i < 6; i++ {
		if _, err := client.ListTools(ctx); err != nil {
			break
		}
		// A start that unexpectedly succeeded would be a bug in the fake server.
	}
	if got := client.State(); got != StateFailed {
		t.Fatalf("состояние = %v, want упал", got)
	}
	if client.LastError() == nil {
		t.Fatal("причина отказа должна быть сохранена")
	}
}

// TestSupervisorRestartLimitBoundsRestarts checks the restart counter never grows
// past the configured budget.
func TestSupervisorRestartLimitBoundsRestarts(t *testing.T) {
	opts := serverOptions()
	opts.MaxRestarts = 2
	client := newFakeClientWithOptions(t, opts, nil)
	defer client.Close()
	ctx := context.Background()

	if _, err := client.ListTools(ctx); err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	// Crash the server repeatedly; each time it is restarted, up to the budget.
	for i := 0; i < 5; i++ {
		if _, err := client.CallTool(ctx, "die", map[string]any{}); err != nil {
			_ = err
		}
		// The budget is spent once the server stops coming back.
		if waitFor(5*time.Second, func() bool {
			return client.State() == StateFailed || client.Restarts() >= opts.MaxRestarts
		}) {
			break
		}
	}
	if got := client.Restarts(); got > opts.MaxRestarts {
		t.Fatalf("перезапусков = %d, больше лимита %d", got, opts.MaxRestarts)
	}
}

// TestSupervisorCloseAfterCrash checks that closing a server that crashed on its
// own is clean: no process is left behind and no restart happens afterwards.
func TestSupervisorCloseAfterCrash(t *testing.T) {
	client := newFakeClient(t, nil)
	ctx := context.Background()
	if _, err := client.ListTools(ctx); err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	pid := client.processID(t)

	if _, err := client.CallTool(ctx, "die", map[string]any{}); err != nil {
		_ = err
	}
	// The crash may or may not have been noticed before the close; what must hold
	// is that after the close nothing is running and nothing starts again.
	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Give a restart that was already under way a chance to happen.
	time.Sleep(400 * time.Millisecond)
	if state := client.State(); state == StateRunning {
		t.Fatalf("сервер был перезапущен после Close, состояние %v", state)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("повторный Close: %v", err)
	}
	if _, err := client.CallTool(ctx, "echo", map[string]any{"text": "x"}); err == nil {
		t.Fatal("после Close вызов не должен проходить")
	}
	// The original process is gone, and no new one took its place.
	if alive, _ := processAlive(pid); alive {
		t.Fatalf("процесс %d всё ещё жив", pid)
	}
}
