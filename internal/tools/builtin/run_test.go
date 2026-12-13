package builtin

import (
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"
)

// shOnly skips tests that need a POSIX shell.
func shOnly(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell tests run on POSIX only")
	}
}

func TestRunCommandApproved(t *testing.T) {
	shOnly(t)
	ws := newWS(t)
	var seen []string
	approve := func(command string) (bool, error) {
		seen = append(seen, command)
		return true, nil
	}
	tool := NewRunCommand(ws, approve, 0)

	out, err := call(t, tool, `{"command":"echo привет"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "код выхода: 0") || !strings.Contains(out, "привет") {
		t.Errorf("output = %q", out)
	}
	if len(seen) != 1 || seen[0] != "echo привет" {
		t.Errorf("approve saw %v", seen)
	}

	// The command runs in the workspace root.
	out, err = call(t, tool, `{"command":"pwd"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, ws.Root()) {
		t.Errorf("pwd = %q, want the workspace root %q", out, ws.Root())
	}

	// A non-zero exit is reported as output, not as a tool failure.
	out, err = call(t, tool, `{"command":"exit 3"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "код выхода: 3") {
		t.Errorf("exit code output = %q", out)
	}
}

func TestRunCommandRefused(t *testing.T) {
	shOnly(t)
	ws := newWS(t)
	tool := NewRunCommand(ws, func(string) (bool, error) { return false, nil }, 0)
	out, err := call(t, tool, `{"command":"touch marker"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "не подтвердил") {
		t.Errorf("refusal output = %q", out)
	}

	// The command never ran.
	if _, err := ws.Stat("marker"); err == nil {
		t.Error("the refused command ran anyway")
	}
}

func TestRunCommandApprovalError(t *testing.T) {
	shOnly(t)
	ws := newWS(t)
	boom := errors.New("ввод закрыт")
	tool := NewRunCommand(ws, func(string) (bool, error) { return false, boom }, 0)
	if _, err := call(t, tool, `{"command":"echo x"}`); !errors.Is(err, boom) {
		t.Errorf("error = %v, want the approval failure", err)
	}
}

func TestRunCommandWithoutApprover(t *testing.T) {
	shOnly(t)
	ws := newWS(t)
	tool := NewRunCommand(ws, nil, 0)
	if _, err := call(t, tool, `{"command":"echo x"}`); err == nil {
		t.Error("ran a command without confirmation support")
	}
	if _, err := call(t, tool, `{"timeout_seconds":5}`); err == nil {
		t.Error("accepted a call without a command")
	}
}

func TestRunCommandTimeout(t *testing.T) {
	shOnly(t)
	ws := newWS(t)
	tool := NewRunCommand(ws, func(string) (bool, error) { return true, nil }, 150*time.Millisecond)
	start := time.Now()
	_, err := call(t, tool, `{"command":"sleep 5"}`)
	if err == nil || !strings.Contains(err.Error(), "не завершилась") {
		t.Fatalf("timeout error = %v", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("the timed-out command kept running for %s", elapsed)
	}
}

func TestRunCommandOutputLimit(t *testing.T) {
	shOnly(t)
	ws := newWS(t)
	tool := NewRunCommand(ws, func(string) (bool, error) { return true, nil }, 0)
	out, err := call(t, tool, `{"command":"seq 1 40000"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "показан хвост") {
		t.Errorf("output lacks the truncation marker (%d bytes)", len(out))
	}
	if !strings.Contains(out, "40000") {
		t.Errorf("the tail of the output was dropped (%d bytes)", len(out))
	}
	if len(out) > maxRunOutput+300 {
		t.Errorf("output is %d bytes, want around %d", len(out), maxRunOutput)
	}
}
