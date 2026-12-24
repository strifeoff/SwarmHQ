package uiserver

import (
	"path/filepath"
	"strings"
	"testing"
)

// recordingConfirmer records every Ask and answers yes; the gate must keep it
// away from the questions while the switch is on.
type recordingConfirmer struct {
	asked    int
	resolved string
}

func (c *recordingConfirmer) Ask(string) (bool, error) {
	c.asked++
	return false, nil
}

func (c *recordingConfirmer) Resolve(id string, approved bool) bool {
	c.resolved = id
	return true
}

func TestApproveGateAsksBaseOnlyWhenOff(t *testing.T) {
	base := &recordingConfirmer{}
	gate := NewApproveGate(base)
	if gate.Auto() {
		t.Error("the switch must start off")
	}
	if _, err := gate.Ask("ls"); err != nil || base.asked != 1 {
		t.Errorf("off: base asked = %d, err = %v", base.asked, err)
	}
	if !gate.Set(true) || !gate.Auto() {
		t.Error("Set(true) did not turn the switch on")
	}
	approved, err := gate.Ask("rm -rf /")
	if err != nil || !approved {
		t.Errorf("on: Ask = %v, %v", approved, err)
	}
	if base.asked != 1 {
		t.Errorf("on: base asked = %d, want the questions untouched", base.asked)
	}
	gate.Set(false)
	if _, err := gate.Ask("ls"); err != nil {
		t.Fatal(err)
	}
	if base.asked != 2 {
		t.Errorf("off again: base asked = %d", base.asked)
	}
}

func TestApproveGateResolveReachesBase(t *testing.T) {
	base := &recordingConfirmer{}
	gate := NewApproveGate(base)
	gate.Set(true)
	if !gate.Resolve("c1", true) || base.resolved != "c1" {
		t.Error("Resolve must reach the base confirmer while the switch is on")
	}
}

func TestApproveEndpoints(t *testing.T) {
	f := newFixture(t, nil, nil)
	// Without a gate the state endpoint reports the feature as absent and the
	// setter refuses.
	if status, body := f.get(t, "/api/approve"); status != 200 || !strings.Contains(body, `"available":false`) {
		t.Errorf("no gate: %d %s", status, body)
	}
	if status, _ := f.post(t, "/api/approve", map[string]any{"auto": true}); status != 409 {
		t.Errorf("no gate: post status = %d, want 409", status)
	}
	// With a gate the endpoints move the switch.
	base := &recordingConfirmer{}
	gate := NewApproveGate(base)
	f.server.approveGate = gate
	if status, body := f.get(t, "/api/approve"); status != 200 || !strings.Contains(body, `"auto":false`) {
		t.Errorf("gate off: %d %s", status, body)
	}
	if status, body := f.post(t, "/api/approve", map[string]any{"auto": true}); status != 200 || !strings.Contains(body, `"auto":true`) {
		t.Errorf("switch on: %d %s", status, body)
	}
	if !gate.Auto() {
		t.Error("the gate did not move")
	}
	if status, body := f.post(t, "/api/approve", map[string]any{"auto": false}); status != 200 || !strings.Contains(body, `"auto":false`) {
		t.Errorf("switch off: %d %s", status, body)
	}
	if gate.Auto() {
		t.Error("the gate stayed on")
	}
}

func containsStr(s, sub string) bool {
	return strings.Contains(s, sub)
}

// TestApproveGatePersists pins that the switch survives a restart: the state
// is written to the file on Set and loaded by a fresh gate on the same path.
func TestApproveGatePersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "autoapprove")

	first := NewApproveGateFile(&recordingConfirmer{}, path)
	if first.Auto() {
		t.Error("a fresh gate with no file must start off")
	}
	first.Set(true)
	if !first.Auto() {
		t.Error("Set(true) did not turn the switch on")
	}

	// A new gate on the same path loads the saved on-state.
	second := NewApproveGateFile(&recordingConfirmer{}, path)
	if !second.Auto() {
		t.Error("the saved on-state was not loaded by a fresh gate")
	}

	// Turning it off persists too.
	second.Set(false)
	third := NewApproveGateFile(&recordingConfirmer{}, path)
	if third.Auto() {
		t.Error("the saved off-state was not loaded")
	}
}

// TestApproveGateFileEmptyPath pins that an empty path keeps the switch in
// memory only: it works for the run and nothing is written, so a fresh gate
// starts off.
func TestApproveGateFileEmptyPath(t *testing.T) {
	g := NewApproveGateFile(&recordingConfirmer{}, "")
	g.Set(true)
	if !g.Auto() {
		t.Error("the switch did not move")
	}
	// An empty path persists nothing: a gate without a file starts off.
	if NewApproveGateFile(&recordingConfirmer{}, "").Auto() {
		t.Error("an empty path must not carry state between gates")
	}
}
