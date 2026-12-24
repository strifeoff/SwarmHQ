package uiserver

// This file checks the dialog endpoints: the read of the stored list, the
// write, and the refusals. The list is opaque JSON to the server, so the tests
// round-trip a dialog through a file and check it comes back unchanged.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newFixtureDialogs is newFixture with a dialogs file the endpoints read and
// write; an empty path disables both endpoints.
func newFixtureDialogs(t *testing.T, path string) *fixture {
	t.Helper()
	f := newFixture(t, nil, nil)
	f.server.dialogs = path
	return f
}

// TestDialogsRoundTrip stores a dialog list and reads it back unchanged. A
// missing file reads as an empty list, not an error.
func TestDialogsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "dialogs.json")
	f := newFixtureDialogs(t, path)

	// The first run: no file yet, so the list is empty.
	status, body := f.get(t, "/api/dialogs")
	if status != 200 || !strings.Contains(body, `"dialogs":[]`) {
		t.Fatalf("GET before any save = %d %s", status, body)
	}

	dialogs := []map[string]any{
		{"id": "d1", "title": "Первый", "role": "chat", "messages": []map[string]any{{"kind": "user", "who": "chat", "text": "привет"}}},
		{"id": "d2", "title": "Второй", "role": "", "messages": []map[string]any{}},
	}
	status, body = f.post(t, "/api/dialogs", map[string]any{"dialogs": dialogs})
	if status != 200 {
		t.Fatalf("POST = %d %s", status, body)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the dialogs file was not written: %v", err)
	}

	status, body = f.get(t, "/api/dialogs")
	if status != 200 {
		t.Fatalf("GET after save = %d %s", status, body)
	}
	for _, want := range []string{`"id":"d1"`, `"title":"Первый"`, `"text":"привет"`, `"id":"d2"`} {
		if !strings.Contains(body, want) {
			t.Errorf("GET body is missing %s: %s", want, body)
		}
	}

	// A second save replaces the first; the list does not grow.
	status, _ = f.post(t, "/api/dialogs", map[string]any{"dialogs": []map[string]any{{"id": "d3", "title": "Третий"}}})
	if status != 200 {
		t.Fatalf("second POST = %d", status)
	}
	_, body = f.get(t, "/api/dialogs")
	if strings.Contains(body, `"id":"d1"`) || !strings.Contains(body, `"id":"d3"`) {
		t.Errorf("the list was not replaced: %s", body)
	}
}

// TestDialogsRefusals checks the rejected shapes: a body that is not an array,
// an empty list, and a run without a dialogs path.
func TestDialogsRefusals(t *testing.T) {
	f := newFixtureDialogs(t, filepath.Join(t.TempDir(), "dialogs.json"))

	if status, _ := f.post(t, "/api/dialogs", map[string]any{"dialogs": "не массив"}); status != 400 {
		t.Errorf("a non-array list: status = %d, want 400", status)
	}
	if status, _ := f.post(t, "/api/dialogs", map[string]any{}); status != 400 {
		t.Errorf("a missing list: status = %d, want 400", status)
	}

	// A run without a dialogs path reports that saving is unavailable.
	off := newFixture(t, nil, nil)
	if status, _ := off.get(t, "/api/dialogs"); status != 409 {
		t.Errorf("GET without a path: status = %d, want 409", status)
	}
	if status, _ := off.post(t, "/api/dialogs", map[string]any{"dialogs": []any{}}); status != 409 {
		t.Errorf("POST without a path: status = %d, want 409", status)
	}
}
