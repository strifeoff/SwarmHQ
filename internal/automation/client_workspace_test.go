package automation

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agentum/internal/core"
)

func TestClientWorkspaceConsent(t *testing.T) {
	c := Controller{root: t.TempDir(), runtime: devRuntime{}}
	p := Placement{Class: "network", Ref: "Network/pc1/ClaudeCode/sonnet", Tools: true}
	j := devFixture()
	j.Spec.External = true
	check := func(want bool, kind string, format bool) {
		t.Helper()
		call := Call{Placement: p}
		c.configureClientWorkspace(j, Task{Kind: kind}, &call, format)
		if (call.ClientWorkspace != nil) != want {
			t.Fatal("unexpected access", kind, format, p)
		}
	}
	check(false, "work", false)
	if err := c.control(&j, Request{Action: "develop", Value: "allow-local-execution"}); err != nil {
		t.Fatal(err)
	}
	check(false, "work", false)
	j.State = "waiting_plan"
	if err := c.control(&j, Request{Action: "develop", Value: "allow-local-execution", ClientTools: true}); err != nil {
		t.Fatal(err)
	}
	check(true, "work", false)
	check(true, "repair", false)
	check(false, "plan", false)
	check(false, "review", false)
	check(false, "work", true)
	p.Tools = false
	check(false, "work", false)
	p.Tools = true
	p.Ref = "Network/pc1/Other/sonnet"
	check(false, "work", false)
	p.Ref, p.ChatGPT = "Network/pc1/MyGPT/gpt-5", true
	check(true, "work", false)
	p.Ref, p.Class = "MyGPT/gpt-5", "cloud"
	check(true, "repair", false)
	j.Spec.External = false
	check(false, "repair", false)
	if _, err := os.Stat(filepath.Join(c.root, "src")); !os.IsNotExist(err) {
		t.Fatal("unexpected files")
	}
}

func TestClientWorkspaceRepairAndVerify(t *testing.T) {
	py := "python"
	if runtime.GOOS != "windows" {
		py = "python3"
	}
	if _, err := exec.LookPath(py); err != nil {
		t.Skip(err)
	}
	c := Controller{root: t.TempDir(), runtime: devRuntime{}}
	j := devFixture()
	j.Spec.External = true
	j.Tasks = append(j.Tasks, Task{Kind: "work", State: "running", Assignment: Assignment{ID: "b"}})
	if err := c.control(&j, Request{Action: "develop", Value: "allow-local-execution", ClientTools: true}); err != nil {
		t.Fatal(err)
	}
	task := j.task("b")
	call := Call{Placement: Placement{Class: "network", Ref: "Network/pc1/ClaudeCode/sonnet", Tools: true}}
	c.configureClientWorkspace(j, *task, &call, false)
	w := call.ClientWorkspace
	registry := core.NewToolRegistry()
	for _, tool := range w.Tools() {
		if err := registry.Register(tool); err != nil {
			t.Fatal(err)
		}
	}
	run := func(name string, args any, ok bool) string {
		t.Helper()
		data, _ := json.Marshal(args)
		text, err := registry.Run(t.Context(), core.ToolCall{Name: name, Arguments: data})
		if (err == nil) != ok {
			t.Fatalf("%s: %v %s", name, err, text)
		}
		return text
	}
	for _, p := range []string{"../out.js", "src/lib.js", ".env", ".git/config", "C:/other.js"} {
		run("write_file", Change{p, "bad"}, false)
	}
	run("run_command", map[string]string{"command": "python main.py && echo nope"}, false)
	run("read_file", map[string]string{"path": "private.py"}, false)
	run("write_file", Change{"main.py", "print('verified')\n"}, true)
	run("write_file", Change{"test_result.py", "import unittest\nclass Test(unittest.TestCase):\n def test_result(self): self.assertEqual(1,2)\n"}, true)
	probe := func() string {
		return run("run_command", map[string]string{"command": "python -m unittest discover"}, true)
	}
	if log := probe(); !strings.Contains(log, "failed") || !strings.Contains(log, "AssertionError") {
		t.Fatal(log)
	}
	fixed := "import unittest\nclass Test(unittest.TestCase):\n def test_result(self): self.assertEqual(2+2,4)\n"
	run("write_file", Change{"test_result.py", fixed}, true)
	if log := probe(); !strings.Contains(log, "passed") || !strings.Contains(log, "Ran 1 test") {
		t.Fatal(log)
	}
	if body := run("read_file", map[string]string{"path": "test_result.py"}, true); body != fixed {
		t.Fatal(body)
	}
	if log := run("run_command", map[string]string{"command": "python main.py"}, true); !strings.Contains(log, "verified") {
		t.Fatal(log)
	}
	if filepath.Dir(w.dir) != c.root {
		t.Fatal(w.dir)
	}
	if _, err := os.Stat(filepath.Join(c.root, "main.py")); !os.IsNotExist(err) {
		t.Fatal("parent modified")
	}
	if err := os.WriteFile(filepath.Join(w.dir, "side-effect.py"), []byte("ignored"), 0600); err != nil {
		t.Fatal(err)
	}
	task.PendingWrites = w.staged
	if err := validateAnswer(&j, task, `{"result":"done","changes":[]}`); err != nil {
		t.Fatal(err)
	}
	if len(task.Changes) != 2 || candidateFiles(j)["test_result.py"] != fixed || candidateFiles(j)["side-effect.py"] != "" {
		t.Fatal("unexpected project contents")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := w.Tools()[0].Run(ctx, json.RawMessage(`{"path":"bad.py","content":"bad"}`)); err == nil {
		t.Fatal("cancel ignored")
	}
}
