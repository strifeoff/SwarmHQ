package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// persistSpec is the two-slot specification of the persistence tests: both
// models are answered by a plain server, so a run only ever produces text.
const persistSpec = `{
  "slots": [
    {"role": "orchestrator", "model": "orch", "budgetTokens": 1000},
    {"role": "worker", "model": "work", "budgetTokens": 1000}
  ]
}`

// TestRunProjectPersistence walks the whole persistence story: the first run
// appends the journal and saves the slot session inside the workspace, the
// second run reads the journal back and picks the session up, and -fresh
// refuses the pickup.
func TestRunProjectPersistence(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(textReply("готово")))
	}))
	t.Cleanup(srv.Close)
	settings := settingsFile(t, srv.URL)
	spec := projectSpec(t, persistSpec)
	ws := t.TempDir()

	// The first run: one question, then the state files must be in place.
	var out strings.Builder
	if err := run(settings, strings.NewReader("привет\n/quit\n"), &out, options{workspace: ws, project: spec}); err != nil {
		t.Fatal(err)
	}
	journalData, err := os.ReadFile(filepath.Join(ws, ".agentum", "journal.jsonl"))
	if err != nil {
		t.Fatalf("the journal file was not written: %v", err)
	}
	for _, want := range []string{`"version":1`, "turn_start", "task_done", "привет"} {
		if !strings.Contains(string(journalData), want) {
			t.Errorf("the journal misses %q:\n%s", want, journalData)
		}
	}
	if _, err := os.Stat(filepath.Join(ws, ".agentum", "sessions", "orchestrator.json")); err != nil {
		t.Errorf("the session of the orchestrator was not saved: %v", err)
	}
	// The worker never ran a task, so it has no session file.
	if _, err := os.Stat(filepath.Join(ws, ".agentum", "sessions", "worker.json")); err == nil {
		t.Error("a slot without tasks got a session file")
	}

	// The second run: /events shows the saved journal, and the session of the
	// orchestrator is picked up.
	out.Reset()
	if err := run(settings, strings.NewReader("/events 40\n/quit\n"), &out, options{workspace: ws, project: spec}); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"журнал дочитан", "подхвачена сохранённая сессия", "turn_start", "привет"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in the second run:\n%s", want, text)
		}
	}

	// The third run with -fresh: the journal is still read back, but the saved
	// session is not picked up.
	out.Reset()
	if err := run(settings, strings.NewReader("/quit\n"), &out, options{workspace: ws, project: spec, fresh: true}); err != nil {
		t.Fatal(err)
	}
	text = out.String()
	if strings.Contains(text, "подхвачена сохранённая сессия") {
		t.Errorf("-fresh picked a session up anyway:\n%s", text)
	}
	if !strings.Contains(text, "журнал дочитан") {
		t.Errorf("-fresh also dropped the journal read-back:\n%s", text)
	}
}

// TestRunProjectSessionModelMismatch checks that a saved session is refused
// when the slot runs under a different model: the history of another model is
// not the continuation of this conversation.
func TestRunProjectSessionModelMismatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(textReply("готово")))
	}))
	t.Cleanup(srv.Close)
	settings := settingsFile(t, srv.URL)
	ws := t.TempDir()
	oneSlot := `{"slots": [{"role": "worker", "model": "work", "budgetTokens": 1000}]}`

	var outFirst strings.Builder
	if err := run(settings, strings.NewReader("привет\n/quit\n"), &outFirst, options{workspace: ws, project: projectSpec(t, oneSlot)}); err != nil {
		t.Fatal(err)
	}
	// The same slot under another model does not pick the session up.
	other := `{"slots": [{"role": "worker", "model": "other", "budgetTokens": 1000}]}`
	var out strings.Builder
	if err := run(settings, strings.NewReader("/quit\n"), &out, options{workspace: ws, project: projectSpec(t, other)}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "подхвачена сохранённая сессия") {
		t.Errorf("a session of another model was picked up:\n%s", out.String())
	}
}
