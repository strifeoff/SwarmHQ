package uiserver

// This file holds the runtime auto-approval switch: a Confirmer in front of
// the real one that answers every command with yes while it is on, so the
// interface can toggle it from the composer without a restart. The -yes flag
// is the same decision fixed for the whole run; the switch decides per moment.
// The switch can persist its state to a file so the choice survives a restart,
// which is what the interface relies on: a user who turns it on expects it to
// stay on across the rebuilds and relaunches the run goes through.

import (
	"os"
	"strconv"
	"strings"
	"sync"
)

// ApproveGate is a Confirmer wrapper with a mutable auto-approve state. While
// auto is on, Ask approves without asking the user and without touching the
// broker, so no dialog appears and nothing waits. Resolve always reaches the
// base confirmer, so a question that was open when the switch went on can
// still be answered. It is safe for concurrent use.
type ApproveGate struct {
	base Confirmer
	// path is the file the state persists to; empty keeps the state in memory
	// only, so the switch starts off and does not survive a restart.
	path string

	mu   sync.Mutex
	auto bool
}

// NewApproveGate wraps a confirmer with a switch that starts off: the run
// asks for every command until the interface turns it on.
func NewApproveGate(base Confirmer) *ApproveGate {
	return &ApproveGate{base: base}
}

// NewApproveGateFile wraps a confirmer with a switch whose state persists to a
// file, so the choice survives a restart. Any saved state is loaded at once; a
// missing or unreadable file starts the switch off. An empty path behaves like
// NewApproveGate.
func NewApproveGateFile(base Confirmer, path string) *ApproveGate {
	g := &ApproveGate{base: base, path: path}
	if path != "" {
		if data, err := os.ReadFile(path); err == nil {
			g.auto = strings.TrimSpace(string(data)) == "true"
		}
	}
	return g
}

// Ask approves outright while the switch is on; otherwise it asks the base.
func (g *ApproveGate) Ask(command string) (bool, error) {
	if g.Auto() {
		return true, nil
	}
	return g.base.Ask(command)
}

// Resolve answers one open question of the base confirmer, whatever the
// switch says.
func (g *ApproveGate) Resolve(id string, approved bool) bool {
	return g.base.Resolve(id, approved)
}

// Auto reports whether commands are approved without asking.
func (g *ApproveGate) Auto() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.auto
}

// Set moves the switch and reports its new state. Turning it off leaves the
// commands already approved to finish; it only stops new approvals. When the
// gate persists to a file, the new state is written there so it survives a
// restart.
func (g *ApproveGate) Set(auto bool) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.auto = auto
	g.save()
	return g.auto
}

// save writes the current state to the persistence file. The caller holds the
// mutex; an empty path or a write failure is not fatal — the switch still works
// for this run, it just does not survive the next one.
func (g *ApproveGate) save() {
	if g.path == "" {
		return
	}
	_ = os.WriteFile(g.path, []byte(strconv.FormatBool(g.auto)), 0o600)
}
