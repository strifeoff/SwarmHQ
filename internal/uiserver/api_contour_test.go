package uiserver

import (
	"net/http"
	"testing"
	"time"
)

// TestContourSwitch asks for a restart in another contour and checks the
// answer, the journal record, and that the restart hook fires with the name.
func TestContourSwitch(t *testing.T) {
	f := newFixture(t, nil, nil)
	f.server.contour = "stable"
	old := restartDelay
	restartDelay = time.Millisecond
	t.Cleanup(func() { restartDelay = old })
	done := make(chan string, 1)
	f.server.restart = func(contour string) { done <- contour }

	status, body := f.post(t, "/api/contour", map[string]string{"contour": "dev"})
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	select {
	case got := <-done:
		if got != "dev" {
			t.Errorf("the restart hook got %q, want dev", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the restart never fired")
	}
	found := false
	for _, ev := range f.journal.Snapshot() {
		if ev.Kind == "contour_switch" && ev.Payload["from"] == "stable" && ev.Payload["to"] == "dev" {
			found = true
		}
	}
	if !found {
		t.Error("the journal misses the contour_switch event")
	}

	// The contour the run already lives in and an empty name are refused.
	if status, _ := f.post(t, "/api/contour", map[string]string{"contour": "stable"}); status != 400 {
		t.Errorf("same contour: status = %d, want 400", status)
	}
	if status, _ := f.post(t, "/api/contour", map[string]string{"contour": "  "}); status != 400 {
		t.Errorf("empty contour: status = %d, want 400", status)
	}
}

// TestContourUnavailable checks that a run without a restart hook refuses the
// endpoint, and that the endpoint sits behind the session-token guard.
func TestContourUnavailable(t *testing.T) {
	f := newFixture(t, nil, nil)
	f.server.contour = "stable"
	if status, _ := f.post(t, "/api/contour", map[string]string{"contour": "dev"}); status != 409 {
		t.Errorf("without a hook: status = %d, want 409", status)
	}
	resp, err := f.http.Client().Post(f.http.URL+"/api/contour", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status without a token = %d, want 401", resp.StatusCode)
	}
}
