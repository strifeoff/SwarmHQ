package ospack

// Tests for the OS automation pack. Everything runs against a fake execer and
// a fake confirmation, so no real command is ever started; the platform
// mappings are checked through the same functions the tools use, which keeps
// the suite green on every host.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"agentum/internal/agentlog"
	"agentum/internal/core"
)

// fakeExecer records the commands the tools start.
type fakeExecer struct {
	mu    sync.Mutex
	calls []execCall
	out   string
	err   error
}

type execCall struct {
	name    string
	args    []string
	timeout time.Duration
}

func (f *fakeExecer) Run(_ context.Context, name string, args []string, timeout time.Duration) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, execCall{name, args, timeout})
	return f.out, f.err
}

func (f *fakeExecer) last() execCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return execCall{}
	}
	return f.calls[len(f.calls)-1]
}

func (f *fakeExecer) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// yes approves everything; no refuses everything.
func yes(string) (bool, error) { return true, nil }

func no(string) (bool, error) { return false, nil }

// lookup finds everything, so the tests do not depend on the host system.
func lookup(string) (string, error) { return "fake", nil }

func newPack(t *testing.T) (Options, *fakeExecer, *agentlog.Journal) {
	t.Helper()
	exec := &fakeExecer{out: "вывод команды"}
	journal := agentlog.NewJournal(0)
	return Options{Journal: journal, Exec: exec, LookPath: lookup}, exec, journal
}

func toolByName(t *testing.T, tools []core.Tool, name string) core.Tool {
	t.Helper()
	for _, tool := range tools {
		if tool.Name() == name {
			return tool
		}
	}
	t.Fatalf("tool %q is not registered", name)
	return nil
}

func run(t *testing.T, tool core.Tool, args string) (string, error) {
	t.Helper()
	return tool.Run(context.Background(), json.RawMessage(args))
}

// findEvent looks for a journal event with the kind and the payload pairs.
func findEvent(events []agentlog.Event, kind string, pairs ...string) bool {
	for _, ev := range events {
		if ev.Kind != kind {
			continue
		}
		ok := true
		for i := 0; i+1 < len(pairs); i += 2 {
			if ev.Payload[pairs[i]] != pairs[i+1] {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestNewTools(t *testing.T) {
	opts, _, _ := newPack(t)
	tools := NewTools(opts, yes)
	want := []string{"open_url", "run_applescript", "run_powershell", "run_shell_script", "notify"}
	if len(tools) != len(want) {
		t.Fatalf("NewTools() returned %d tools, want %d", len(tools), len(want))
	}
	registry := core.NewToolRegistry()
	for i, tool := range tools {
		if tool.Name() != want[i] {
			t.Errorf("tools[%d].Name() = %q, want %q", i, tool.Name(), want[i])
		}
		if tool.Description() == "" {
			t.Errorf("%s has no description", tool.Name())
		}
		if params := tool.Parameters(); params["type"] != "object" {
			t.Errorf("%s parameters = %+v", tool.Name(), params)
		}
		if err := registry.Register(tool); err != nil {
			t.Fatal(err)
		}
	}
	// Only open_url may reach the internet: the data policy checks it.
	open, _ := registry.Get("open_url")
	interner, ok := open.(core.InternetTooler)
	if !ok || !interner.Internet() {
		t.Error("open_url must be an internet tool")
	}
	for _, name := range want[1:] {
		tool, _ := registry.Get(name)
		if it, ok := tool.(core.InternetTooler); ok && it.Internet() {
			t.Errorf("%s must not be an internet tool", name)
		}
	}
}

func TestOpenURLValidation(t *testing.T) {
	opts, exec, _ := newPack(t)
	tool := toolByName(t, NewTools(opts, yes), "open_url")
	for _, bad := range []string{``, `ftp://example.com`, `file:///etc/passwd`, `javascript:alert(1)`, `http://`, `http://user:pass@example.com`, "not a url"} {
		if _, err := run(t, tool, `{"url":`+quote(bad)+`}`); err == nil {
			t.Errorf("open_url(%q) accepted a bad address", bad)
		}
	}
	if exec.count() != 0 {
		t.Error("a bad address must not start a command")
	}
}

func TestOpenURLFlow(t *testing.T) {
	opts, exec, journal := newPack(t)
	tools := NewTools(opts, yes)
	tool := toolByName(t, tools, "open_url")

	// The user refuses: nothing runs, the journal shows the denial.
	refuse := toolByName(t, NewTools(opts, no), "open_url")
	out, err := run(t, refuse, `{"url":"https://example.com"}`)
	if err != nil || !strings.Contains(out, "не подтвердил") {
		t.Errorf("refused open_url = %q, %v", out, err)
	}
	if exec.count() != 0 {
		t.Error("a refused address must not start a command")
	}
	if !findEvent(journal.Snapshot(), agentlog.KindCapabilityOp, "tool", "open_url", "state", "denied") {
		t.Error("the journal misses the denied event")
	}

	// The user approves: the platform command runs with the timeout.
	out, err = run(t, tool, `{"url":"https://example.com","timeout_seconds":5}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "example.com") {
		t.Errorf("open_url output = %q", out)
	}
	call := exec.last()
	wantName, wantArgs, _ := openURLArgs("https://example.com")
	if call.name != wantName || strings.Join(call.args, "|") != strings.Join(wantArgs, "|") {
		t.Errorf("open_url ran %q %v, want %q %v", call.name, call.args, wantName, wantArgs)
	}
	if call.timeout != 5*time.Second {
		t.Errorf("open_url timeout = %s, want 5s", call.timeout)
	}
	if !findEvent(journal.Snapshot(), agentlog.KindCapabilityOp, "tool", "open_url", "state", "done") {
		t.Error("the journal misses the done event")
	}

	// No confirmation available: the tool refuses instead of running.
	blind := toolByName(t, NewTools(opts, nil), "open_url")
	if _, err := run(t, blind, `{"url":"https://example.com"}`); err == nil {
		t.Error("open_url ran without a confirmer")
	}
}

func TestOpenURLTimeoutCap(t *testing.T) {
	opts, exec, _ := newPack(t)
	tool := toolByName(t, NewTools(opts, yes), "open_url")
	if _, err := run(t, tool, `{"url":"https://example.com","timeout_seconds":999999}`); err != nil {
		t.Fatal(err)
	}
	if got := exec.last().timeout; got != MaxTimeout {
		t.Errorf("timeout = %s, want the %s cap", got, MaxTimeout)
	}
}

func TestRunScriptSupport(t *testing.T) {
	opts, exec, journal := newPack(t)
	tools := NewTools(opts, yes)
	kinds := map[string]string{
		"run_applescript":  "applescript",
		"run_powershell":   "powershell",
		"run_shell_script": "shell",
	}
	supported := map[string]bool{
		"run_applescript":  hasApplescript,
		"run_powershell":   hasPowerShell,
		"run_shell_script": hasShellScript,
	}
	for name, kind := range kinds {
		tool := toolByName(t, tools, name)
		out, err := run(t, tool, `{"script":"echo hi"}`)
		if supported[name] {
			if err != nil {
				t.Errorf("%s = %v, want a run", name, err)
				continue
			}
			wantName, wantArgs, ok := scriptArgs(kind, "echo hi")
			if !ok {
				t.Fatalf("scriptArgs(%q) is unavailable on a supported platform", kind)
			}
			call := exec.last()
			if call.name != wantName || strings.Join(call.args, "|") != strings.Join(wantArgs, "|") {
				t.Errorf("%s ran %q %v, want %q %v", name, call.name, call.args, wantName, wantArgs)
			}
		} else {
			if err == nil || !strings.Contains(err.Error(), "доступен только") {
				t.Errorf("%s on an unsupported platform = %q, %v", name, out, err)
			}
			if !findEvent(journal.Snapshot(), agentlog.KindCapabilityMissing, "tool", name) {
				t.Errorf("the journal misses the missing event of %s", name)
			}
		}
	}
}

func TestRunScriptRefused(t *testing.T) {
	opts, exec, _ := newPack(t)
	name := "run_shell_script"
	if !hasShellScript {
		name = "run_applescript"
		if !hasApplescript {
			t.Skip("no script language on this platform")
		}
	}
	tool := toolByName(t, NewTools(opts, no), name)
	out, err := run(t, tool, `{"script":"echo hi"}`)
	if err != nil || !strings.Contains(out, "не подтвердил") {
		t.Errorf("refused %s = %q, %v", name, out, err)
	}
	if exec.count() != 0 {
		t.Error("a refused script must not run")
	}
}

func TestNotifyFlow(t *testing.T) {
	opts, exec, journal := newPack(t)
	tool := toolByName(t, NewTools(opts, yes), "notify")
	if _, err := run(t, tool, `{}`); err == nil {
		t.Error("notify accepted a missing body")
	}
	if !hasNotify {
		if _, err := run(t, tool, `{"body":"привет"}`); err == nil {
			t.Error("notify ran on a platform without notifications")
		}
		return
	}
	out, err := run(t, tool, `{"body":"привет","title":"Тест"}`)
	if err != nil {
		t.Fatal(err)
	}
	if out != "уведомление показано" {
		t.Errorf("notify output = %q", out)
	}
	wantName, _, _ := notifyArgs("Тест", "привет")
	if exec.last().name != wantName {
		t.Errorf("notify ran %q, want %q", exec.last().name, wantName)
	}
	if !findEvent(journal.Snapshot(), agentlog.KindCapabilityOp, "tool", "notify", "state", "done") {
		t.Error("the journal misses the notify event")
	}
}

func TestNotifyMissingProgram(t *testing.T) {
	opts, _, _ := newPack(t)
	opts.LookPath = func(string) (string, error) { return "", errors.New("not found") }
	tool := toolByName(t, NewTools(opts, yes), "notify")
	if _, err := run(t, tool, `{"body":"привет"}`); err == nil {
		t.Error("notify ran without the notification program")
	}
}

func TestClip(t *testing.T) {
	if got := clip("  короткое  ", 10); got != "короткое" {
		t.Errorf("clip = %q", got)
	}
	long := strings.Repeat("д", 50)
	got := clip(long, 10)
	if len([]rune(got)) != 11 { // 10 runes plus the ellipsis
		t.Errorf("clip length = %d runes", len([]rune(got)))
	}
}
