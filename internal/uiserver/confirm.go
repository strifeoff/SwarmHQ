package uiserver

// This file implements the run_command confirmations: a question is announced
// in the event journal so that the interface can show it as a dialog, and it is
// answered by /api/confirm or forgotten after a timeout. Nothing runs before
// the user says yes.

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"agentum/internal/agentlog"
)

// Broker answers run_command questions from the interface. A question waits for
// an answer while the model call is blocked, so a forgotten dialog cannot let a
// command run on its own: it expires and the command is refused.
type Broker struct {
	journal *agentlog.Journal
	timeout time.Duration

	mu      sync.Mutex
	seq     int
	pending map[string]chan bool
}

// NewBroker returns a broker recording its questions in the journal. A nil
// journal keeps the questions to itself, and a non-positive timeout falls back
// to the default five minutes.
func NewBroker(journal *agentlog.Journal) *Broker {
	return &Broker{journal: journal, timeout: confirmTimeout, pending: make(map[string]chan bool)}
}

// Ask announces one command and blocks until the user answered, refused it, or
// the question expired. It matches the confirmation callback of the run_command
// tool.
func (b *Broker) Ask(command string) (bool, error) {
	b.mu.Lock()
	b.seq++
	id := fmt.Sprintf("c%d", b.seq)
	answers := make(chan bool, 1)
	b.pending[id] = answers
	b.mu.Unlock()
	b.announce(id, command, "pending")
	defer func() {
		b.mu.Lock()
		delete(b.pending, id)
		b.mu.Unlock()
	}()

	select {
	case approved := <-answers:
		state := "denied"
		if approved {
			state = "approved"
		}
		b.announce(id, command, state)
		return approved, nil
	case <-time.After(b.timeout):
		b.announce(id, command, "timeout")
		return false, errors.New("подтверждение команды не получено")
	}
}

// Resolve answers one pending question, reporting false when the identifier is
// unknown or the question has already been answered.
func (b *Broker) Resolve(id string, approved bool) bool {
	b.mu.Lock()
	answers, ok := b.pending[id]
	if ok {
		answers <- approved
	}
	b.mu.Unlock()
	return ok
}

// announce records the state of one question in the journal, which is what the
// interface listens to.
func (b *Broker) announce(id, command, state string) {
	if b.journal == nil {
		return
	}
	b.journal.Record(confirmSlot, agentlog.KindCommandConfirm, map[string]string{
		"id": id, "command": clip(command, 500), "state": state,
	})
}
