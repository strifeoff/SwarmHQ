package browser

// Tests for the browser tools. Every test injects a fake driver, so no real
// browser is ever started and the suite runs on any host; the integration
// test against a real Chrome lives in browser_integration_test.go behind the
// browser_integration build tag.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"agentum/internal/agentlog"
	"agentum/internal/core"
)

// fakeDriver records the actions the tools take.
type fakeDriver struct {
	mu sync.Mutex

	navigated []string
	clicked   []string
	evaluated []string

	png     []byte
	text    string
	err     error
	profile string
	closed  bool
}

func (f *fakeDriver) Navigate(_ context.Context, raw string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.navigated = append(f.navigated, raw)
	return nil
}

func (f *fakeDriver) Screenshot(context.Context) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.png, f.err
}

func (f *fakeDriver) Text(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.text, f.err
}

func (f *fakeDriver) Click(_ context.Context, selector string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.clicked = append(f.clicked, selector)
	return nil
}

func (f *fakeDriver) Evaluate(_ context.Context, script string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", f.err
	}
	f.evaluated = append(f.evaluated, script)
	return "результат", nil
}

func (f *fakeDriver) ProfileDir() string { return f.profile }

func (f *fakeDriver) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func yes(string) (bool, error) { return true, nil }

func no(string) (bool, error) { return false, nil }

func newBrowser(t *testing.T, driver Driver, approve Approve) (*Browser, *agentlog.Journal) {
	t.Helper()
	journal := agentlog.NewJournal(0)
	dir := t.TempDir()
	b := New(Config{Driver: driver, ArtifactDir: dir}, Options{Journal: journal, Approve: approve})
	return b, journal
}

func runTool(t *testing.T, tools []core.Tool, name, args string) (string, error) {
	t.Helper()
	for _, tool := range tools {
		if tool.Name() == name {
			return tool.Run(context.Background(), json.RawMessage(args))
		}
	}
	t.Fatalf("tool %q is not registered", name)
	return "", nil
}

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

func quoteOf(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestToolsRegistered(t *testing.T) {
	b, _ := newBrowser(t, &fakeDriver{}, yes)
	tools := b.Tools()
	want := []string{"browser_navigate", "browser_screenshot", "browser_extract_text", "browser_click", "browser_evaluate"}
	if len(tools) != len(want) {
		t.Fatalf("Tools() returned %d tools, want %d", len(tools), len(want))
	}
	registry := core.NewToolRegistry()
	for i, tool := range tools {
		if tool.Name() != want[i] {
			t.Errorf("tools[%d].Name() = %q, want %q", i, tool.Name(), want[i])
		}
		if tool.Description() == "" {
			t.Errorf("%s has no description", tool.Name())
		}
		// Every browser tool is an internet tool: the data policy checks them.
		interner, ok := tool.(core.InternetTooler)
		if !ok || !interner.Internet() {
			t.Errorf("%s must be an internet tool", tool.Name())
		}
		if err := registry.Register(tool); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNavigate(t *testing.T) {
	driver := &fakeDriver{}
	b, journal := newBrowser(t, driver, yes)
	out, err := runTool(t, b.Tools(), "browser_navigate", `{"url":"https://example.com"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "example.com") {
		t.Errorf("output = %q", out)
	}
	if len(driver.navigated) != 1 || driver.navigated[0] != "https://example.com" {
		t.Errorf("navigated = %v", driver.navigated)
	}
	if !findEvent(journal.Snapshot(), agentlog.KindCapabilityOp, "tool", "browser_navigate", "state", "done") {
		t.Error("the journal misses the navigation event")
	}
}

func TestNavigateRejectsBadURL(t *testing.T) {
	driver := &fakeDriver{}
	b, _ := newBrowser(t, driver, yes)
	for _, bad := range []string{``, `ftp://example.com`, `file:///etc/passwd`, `javascript:alert(1)`, `http://`} {
		if _, err := runTool(t, b.Tools(), "browser_navigate", `{"url":`+quoteOf(bad)+`}`); err == nil {
			t.Errorf("browser_navigate(%q) accepted a bad address", bad)
		}
	}
	if len(driver.navigated) != 0 {
		t.Error("a bad address must not navigate")
	}
}

func TestScreenshotArtifact(t *testing.T) {
	driver := &fakeDriver{png: []byte("\x89PNG fake")}
	b, journal := newBrowser(t, driver, yes)
	out, err := runTool(t, b.Tools(), "browser_screenshot", `{"name":"page1"}`)
	if err != nil {
		t.Fatal(err)
	}
	paths := core.ExtractArtifacts(out)
	if len(paths) != 1 || !strings.HasSuffix(paths[0], "page1.png") {
		t.Fatalf("artifacts = %v, output = %q", paths, out)
	}
	data, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "\x89PNG fake" {
		t.Errorf("artifact content = %q", data)
	}
	if !findEvent(journal.Snapshot(), agentlog.KindCapabilityOp, "tool", "browser_screenshot", "state", "done") {
		t.Error("the journal misses the screenshot event")
	}
}

func TestScreenshotBadName(t *testing.T) {
	b, _ := newBrowser(t, &fakeDriver{}, yes)
	for _, bad := range []string{"../evil", "a b", "имя.png", "x" + strings.Repeat("y", 70)} {
		if _, err := runTool(t, b.Tools(), "browser_screenshot", `{"name":`+quoteOf(bad)+`}`); err == nil {
			t.Errorf("browser_screenshot(%q) accepted a bad name", bad)
		}
	}
}

func TestExtractText(t *testing.T) {
	driver := &fakeDriver{text: "  текст страницы  "}
	b, _ := newBrowser(t, driver, yes)
	out, err := runTool(t, b.Tools(), "browser_extract_text", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if out != "текст страницы" {
		t.Errorf("output = %q", out)
	}
}

func TestExtractTextLong(t *testing.T) {
	driver := &fakeDriver{text: strings.Repeat("д", maxTextRunes+100)}
	b, _ := newBrowser(t, driver, yes)
	out, err := runTool(t, b.Tools(), "browser_extract_text", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "текст обрезан") {
		t.Error("a long text is not clipped")
	}
}

func TestClickConfirmations(t *testing.T) {
	driver := &fakeDriver{}
	// Approved: the click runs.
	b, journal := newBrowser(t, driver, yes)
	if _, err := runTool(t, b.Tools(), "browser_click", `{"selector":"#go"}`); err != nil {
		t.Fatal(err)
	}
	if len(driver.clicked) != 1 || driver.clicked[0] != "#go" {
		t.Errorf("clicked = %v", driver.clicked)
	}
	if !findEvent(journal.Snapshot(), agentlog.KindCapabilityOp, "tool", "browser_click", "state", "done") {
		t.Error("the journal misses the click event")
	}
	// Refused: nothing runs, the journal shows the denial.
	driver2 := &fakeDriver{}
	b2, journal2 := newBrowser(t, driver2, no)
	out, err := runTool(t, b2.Tools(), "browser_click", `{"selector":"#go"}`)
	if err != nil || !strings.Contains(out, "не подтвердил") {
		t.Errorf("refused click = %q, %v", out, err)
	}
	if len(driver2.clicked) != 0 {
		t.Error("a refused click must not run")
	}
	if !findEvent(journal2.Snapshot(), agentlog.KindCapabilityOp, "tool", "browser_click", "state", "denied") {
		t.Error("the journal misses the denied event")
	}
	// No confirmer: the click is refused with an error.
	driver3 := &fakeDriver{}
	b3, _ := newBrowser(t, driver3, nil)
	if _, err := runTool(t, b3.Tools(), "browser_click", `{"selector":"#go"}`); err == nil {
		t.Error("click ran without a confirmer")
	}
	if len(driver3.clicked) != 0 {
		t.Error("a click without a confirmer must not run")
	}
	// Missing selector.
	b4, _ := newBrowser(t, &fakeDriver{}, yes)
	if _, err := runTool(t, b4.Tools(), "browser_click", `{"selector":"  "}`); err == nil {
		t.Error("click accepted an empty selector")
	}
}

func TestEvaluateConfirmations(t *testing.T) {
	driver := &fakeDriver{}
	b, journal := newBrowser(t, driver, yes)
	out, err := runTool(t, b.Tools(), "browser_evaluate", `{"script":"1+1"}`)
	if err != nil {
		t.Fatal(err)
	}
	if out != "результат" {
		t.Errorf("output = %q", out)
	}
	if len(driver.evaluated) != 1 || driver.evaluated[0] != "1+1" {
		t.Errorf("evaluated = %v", driver.evaluated)
	}
	if !findEvent(journal.Snapshot(), agentlog.KindCapabilityOp, "tool", "browser_evaluate", "state", "done") {
		t.Error("the journal misses the evaluate event")
	}
	// Refused.
	driver2 := &fakeDriver{}
	b2, _ := newBrowser(t, driver2, no)
	out, err = runTool(t, b2.Tools(), "browser_evaluate", `{"script":"1+1"}`)
	if err != nil || !strings.Contains(out, "не подтвердил") {
		t.Errorf("refused evaluate = %q, %v", out, err)
	}
	if len(driver2.evaluated) != 0 {
		t.Error("a refused script must not run")
	}
	// Empty script.
	b3, _ := newBrowser(t, &fakeDriver{}, yes)
	if _, err := runTool(t, b3.Tools(), "browser_evaluate", `{"script":""}`); err == nil {
		t.Error("evaluate accepted an empty script")
	}
}

func TestBrowserMissing(t *testing.T) {
	// No driver injected and no Chrome: the tool answers with a clear message
	// and a journal event instead of crashing.
	journal := agentlog.NewJournal(0)
	b := New(Config{}, Options{Journal: journal, Approve: yes})
	if path, err := findChrome(); err == nil {
		t.Skipf("a real browser exists (%s); the missing-browser path cannot be tested here", path)
	}
	_, err := runTool(t, b.Tools(), "browser_navigate", `{"url":"https://example.com"}`)
	if err == nil || !strings.Contains(err.Error(), "браузер не найден") {
		t.Errorf("navigate without a browser = %v", err)
	}
	if !findEvent(journal.Snapshot(), agentlog.KindCapabilityMissing, "tool", "browser") {
		t.Error("the journal misses the missing-browser event")
	}
}

func TestCloseInjectedDriver(t *testing.T) {
	driver := &fakeDriver{}
	b, _ := newBrowser(t, driver, yes)
	if _, err := runTool(t, b.Tools(), "browser_navigate", `{"url":"https://example.com"}`); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	// The injected driver belongs to the test: Close must not end it.
	if driver.closed {
		t.Error("Close ended the injected driver")
	}
	if _, err := runTool(t, b.Tools(), "browser_navigate", `{"url":"https://example.org"}`); err != nil {
		t.Fatal(err)
	}
}

func TestDriverError(t *testing.T) {
	driver := &fakeDriver{err: errors.New("упавший браузер")}
	b, journal := newBrowser(t, driver, yes)
	_, err := runTool(t, b.Tools(), "browser_navigate", `{"url":"https://example.com"}`)
	if err == nil || !strings.Contains(err.Error(), "упавший браузер") {
		t.Errorf("navigate error = %v", err)
	}
	if !findEvent(journal.Snapshot(), agentlog.KindCapabilityOp, "tool", "browser_navigate", "state", "error") {
		t.Error("the journal misses the error event")
	}
}
