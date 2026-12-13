package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentum/internal/core"
	"agentum/internal/orchestr"
	"agentum/internal/policy"
	"agentum/internal/providers/openai"
	"agentum/internal/state"
)

// sessionResolver answers the Resolve, ProviderFor and ChatStreamUsage calls
// the project makes at the start and per request; the endpoint is a
// placeholder no request ever reaches, and the bound model is reported exactly
// as the saved session file will hold it.
type sessionResolver struct{}

func (sessionResolver) Resolve(ref string) (core.Provider, string, error) {
	return nil, strings.TrimPrefix(ref, "lan/"), nil
}

func (sessionResolver) ProviderFor(ref string) (policy.ProviderInfo, error) {
	return policy.ProviderInfo{Name: "lan"}, nil
}

func (sessionResolver) ChatStreamUsage(ctx context.Context, ref string, messages []core.Message, tools []core.ToolSpec, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error {
	return nil
}

func newSessionTestProject(t *testing.T) *orchestr.Project {
	t.Helper()
	project, err := orchestr.NewProject(orchestr.Options{
		Slots:    []orchestr.SlotSpec{{Role: "worker", Model: "lan/demo", BudgetTokens: 100}},
		Provider: sessionResolver{},
	})
	if err != nil {
		t.Fatalf("NewProject: %v", err)
	}
	t.Cleanup(project.Shutdown)
	return project
}

// TestRestoreAndSaveSession checks the conversation memory of the interface:
// a saved history is picked up under a matching model and workspace, refused
// under other ones, and a session saved after a finished task is read back.
func TestRestoreAndSaveSession(t *testing.T) {
	root := t.TempDir()
	contour := "stable"
	project := newSessionTestProject(t)
	slot, ok := project.Slot("worker")
	if !ok {
		t.Fatal("worker slot missing")
	}

	messages := []core.Message{{Role: "user", Content: "привет"}}
	// The slot holds the model reference as its specification names it; the
	// session file records the same reference.
	if err := state.SaveSession(root, contour, "worker", "lan/demo", slot.Workspace().String(), messages); err != nil {
		t.Fatal(err)
	}

	restoreSessions(project, root, contour, os.Stdout)
	if got := slot.History(); len(got) != 1 || got[0].Content != "привет" {
		t.Errorf("restored history = %+v", got)
	}

	// A session saved under another model or another workspace is refused, so
	// a conversation continues only under the settings it began under.
	other := newSessionTestProject(t)
	if err := state.SaveSession(root, contour, "worker", "lan/other", slot.Workspace().String(), messages); err != nil {
		t.Fatal(err)
	}
	restoreSessions(other, root, contour, os.Stdout)
	otherSlot, _ := other.Slot("worker")
	if got := otherSlot.History(); len(got) != 0 {
		t.Errorf("a mismatched session was restored: %+v", got)
	}
}

// TestSaveSessionRoundTrip checks the slot's history is persisted after a task
// settles and read back by the next start.
func TestSaveSessionRoundTrip(t *testing.T) {
	root := t.TempDir()
	contour := "dev"
	project := newSessionTestProject(t)

	messages := []core.Message{
		{Role: "user", Content: "вопрос"},
		{Role: "assistant", Content: "ответ"},
	}
	slot, ok := project.Slot("worker")
	if !ok {
		t.Fatal("worker slot missing")
	}
	slot.RestoreHistory(messages)
	saveSession(project, root, contour, "worker")

	next := newSessionTestProject(t)
	restoreSessions(next, root, contour, os.Stdout)
	nextSlot, _ := next.Slot("worker")
	got := nextSlot.History()
	if len(got) != 2 || got[1].Content != "ответ" {
		t.Errorf("round-trip history = %+v", got)
	}

	// The session file lives under the state directory of the contour.
	path := filepath.Join(root, ".agentum-"+contour, "sessions")
	entries, err := os.ReadDir(path)
	if err != nil || len(entries) == 0 {
		t.Errorf("no session file under %s: %v", path, err)
	}
}
