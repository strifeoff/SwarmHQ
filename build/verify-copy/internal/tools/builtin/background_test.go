package builtin

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"agentum/internal/core"
)

// shOnlyBg keeps the background tests on the platforms with a shell.
func shOnlyBg(t *testing.T) {
	t.Helper()
	shOnly(t)
}

// TestBackgroundLifecycle checks the whole loop: a command starts in the
// background, its output can be read while it runs, it finishes on its own,
// and another command can be stopped.
func TestBackgroundLifecycle(t *testing.T) {
	shOnlyBg(t)
	ws := newWS(t)
	approve := func(string) (bool, error) { return true, nil }
	tools := NewBackgroundTools(ws, approve)
	run := func(name string) core.Tool {
		for _, tool := range tools {
			if tool.Name() == name {
				return tool
			}
		}
		t.Fatalf("the tool %s is missing", name)
		return nil
	}

	// A quick command finishes and its output can be read.
	out, err := call(t, run("run_background"), `{"command":"echo привет"}`)
	if err != nil {
		t.Fatal(err)
	}
	id := ""
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "идентификатор: ") {
			id = strings.TrimSpace(strings.TrimPrefix(line, "идентификатор: "))
		}
	}
	if id == "" {
		t.Fatalf("no identifier in %q", out)
	}
	var last string
	for i := 0; i < 100; i++ {
		last, err = call(t, run("command_output"), `{"id":"`+id+`"}`)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(last, "завершилась") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(last, "привет") {
		t.Errorf("the output misses the text: %q", last)
	}
	if !strings.Contains(last, "код выхода 0") {
		t.Errorf("the state misses the exit code: %q", last)
	}

	// A stopped command: the long one is killed and reports its state.
	out, err = call(t, run("run_background"), `{"command":"sleep 30"}`)
	if err != nil {
		t.Fatal(err)
	}
	id = ""
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "идентификатор: ") {
			id = strings.TrimSpace(strings.TrimPrefix(line, "идентификатор: "))
		}
	}
	if _, err := call(t, run("command_stop"), `{"id":"`+id+`"}`); err != nil {
		t.Fatal(err)
	}
	last, err = call(t, run("command_output"), `{"id":"`+id+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(last, "остановлена") {
		t.Errorf("the stopped command reports %q", last)
	}

	// The refusals: an unknown id and an empty one.
	if _, err := call(t, run("command_output"), `{"id":"bg999"}`); err == nil {
		t.Error("command_output accepted an unknown id")
	}
	if _, err := call(t, run("command_stop"), `{"id":""}`); err == nil {
		t.Error("command_stop accepted an empty id")
	}
}

// TestBackgroundApproval checks the confirmation gate: a nil approve refuses,
// a denied command does not start.
func TestBackgroundApproval(t *testing.T) {
	shOnlyBg(t)
	ws := newWS(t)
	tools := NewBackgroundTools(ws, nil)
	var runTool core.Tool
	for _, tool := range tools {
		if tool.Name() == "run_background" {
			runTool = tool
		}
	}
	if _, err := call(t, runTool, `{"command":"echo"}`); err == nil {
		t.Error("run_background ran without a confirmation")
	}
	denied := false
	tools = NewBackgroundTools(ws, func(string) (bool, error) { denied = true; return false, nil })
	for _, tool := range tools {
		if tool.Name() == "run_background" {
			out, err := call(t, tool, `{"command":"echo hi"}`)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, "не подтвердил") {
				t.Errorf("denied run_background = %q", out)
			}
		}
	}
	if !denied {
		t.Error("the approval callback was never asked")
	}
}

// TestBackgroundUnavailable checks the tools of a workspace that cannot run
// local processes.
func TestBackgroundUnavailable(t *testing.T) {
	ws := remoteWS{newWS(t)}
	for _, tool := range NewBackgroundTools(ws, nil) {
		if _, err := tool.Run(context.Background(), json.RawMessage(`{}`)); err == nil {
			t.Errorf("%s ran in a remote workspace", tool.Name())
		}
	}
}
