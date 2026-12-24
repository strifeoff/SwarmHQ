// Package agentlog is the event bus of a running project: a buffered
// in-memory journal of structured events plus live subscriptions for user
// interfaces. The journal is the primary record of what the slots did; the
// subscription channels exist for interfaces that follow the work as it
// happens. The journal itself lives in memory; persistence to a file is
// optional: a run installs a sink that appends the events, and reads a saved
// file back with Load at startup (see the state package).
package agentlog

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// The event kinds the orchestrator records.
const (
	KindTurnStart      = "turn_start"
	KindToolCall       = "tool_call"
	KindToolResult     = "tool_result"
	KindTaskSpawned    = "task_spawned"
	KindTaskDone       = "task_done"
	KindTaskFailed     = "task_failed"
	KindTaskCancelled  = "task_cancelled"
	KindTokensUsed     = "tokens_used"
	KindBudgetExceeded = "budget_exceeded"
	// KindPolicyDenied reports an outgoing action the project data policy
	// refused: a model request to a forbidden provider, a fallback to one, a
	// delegation that would widen the policy, or an internet tool. The payload
	// carries slot, tool_or_provider, and reason.
	KindPolicyDenied = "policy_denied"
	// KindPolicyProjectStart reports the effective data policy of the project
	// after validation, so the journal always shows the rules the run obeys.
	// The payload carries the rendered policy.
	KindPolicyProjectStart = "policy_project_start"
	// KindCommandConfirm reports a run_command question: the payload carries the
	// confirmation identifier, the command, and its state (pending, approved,
	// denied, timeout). Interfaces use it to ask the user before the command runs.
	KindCommandConfirm = "command_confirm"
	// KindUserQuestion reports a question a role put to the user: the payload
	// carries the identifier of the question, its text, its state — pending
	// while it waits, answered or timeout once it is over — and, when the role
	// offered ready answers, their JSON array under "options", which the
	// interface shows as buttons the user clicks.
	KindUserQuestion = "user_question"
	// KindCapabilityOp reports one operation of a capability pack — OS
	// automation, browser, REAPER, or screen. The payload carries pack, tool,
	// detail, and state (done, denied, error), so every operation of every pack
	// is traced on the event bus.
	KindCapabilityOp = "capability_op"
	// KindCapabilityMissing reports a capability pack operation that could not
	// run because a dependency is absent — no REAPER, no Chrome, no screenshot
	// tool. The payload carries pack, tool, and what is missing. The agent keeps
	// running; only the operation fails, with a message the model understands.
	KindCapabilityMissing = "capability_missing"
	// KindSettingsUpdated reports that the settings file was saved through the
	// interface. The payload carries the path of the file; the new providers
	// and models take effect with the next start.
	KindSettingsUpdated = "settings_updated"
	// KindRolesUpdated reports that the role list was saved through the
	// interface. The payload carries the path of the role file; the roles
	// take effect with the restart that follows the save.
	KindRolesUpdated = "roles_updated"
	// KindModelChanged reports that the model of a slot was switched through
	// the interface or the CLI. The payload carries slot and model.
	KindModelChanged = "model_changed"
	// KindContourSwitch reports that the run is about to restart in another
	// contour. The payload carries the contour it leaves and the one it
	// restarts into.
	KindContourSwitch = "contour_switch"
	// KindProjectSwitch reports that the active project folder changed through
	// the interface. The payload carries the folder the run switches to, empty
	// for the plain chat without a folder; the new folder takes effect with the
	// restart that follows the switch.
	KindProjectSwitch = "project_switch"
	// KindFileDiff reports a file the agent changed through write_file or
	// edit_file. The payload carries the path of the file and the unified
	// diff of the change, so the interface can show what changed without
	// asking the model.
	KindFileDiff = "file_diff"
	// KindPermissionsUpdated reports that the command permission list changed
	// through the interface. The payload carries the action (add or remove)
	// and the pattern.
	KindPermissionsUpdated = "permissions_updated"
	// KindMessageSent reports that a steering message was delivered into a
	// running task: the payload carries the task and the message, so the
	// journal shows the guidance next to the work it steered.
	KindMessageSent = "message_sent"
)

// DefaultMaxEvents bounds the journal: once it is full the oldest events are
// dropped to make room for new ones.
const DefaultMaxEvents = 1024

// subBuffer is how many events a subscriber may lag behind before its events
// start being dropped.
const subBuffer = 64

// Event is one journal entry. Payload carries the details of the event as
// flat strings so that the journal stays easy to render and to serialize
// later.
type Event struct {
	Seq     int64             `json:"seq"`
	Time    time.Time         `json:"time"`
	Slot    string            `json:"slot"`
	Kind    string            `json:"kind"`
	Payload map[string]string `json:"payload,omitempty"`
}

// Journal is a buffered, in-memory event journal. It is safe for concurrent
// use, and the nil *Journal is safe to use and records nothing.
type Journal struct {
	mu      sync.Mutex
	seq     int64
	events  []Event
	max     int
	subs    map[*Subscription]struct{}
	sink    func(Event)
	dropped int
}

// NewJournal returns a journal keeping the newest maxEvents entries. A
// non-positive maxEvents falls back to DefaultMaxEvents.
func NewJournal(maxEvents int) *Journal {
	if maxEvents <= 0 {
		maxEvents = DefaultMaxEvents
	}
	return &Journal{max: maxEvents, subs: make(map[*Subscription]struct{})}
}

// Record appends one event, delivers it to every subscriber, and returns the
// stored event. A subscriber whose buffer is full drops the event instead of
// stalling the agents; the drops are counted by Dropped.
func (j *Journal) Record(slot, kind string, payload map[string]string) Event {
	if j == nil {
		return Event{}
	}
	j.mu.Lock()
	j.seq++
	ev := Event{Seq: j.seq, Time: time.Now(), Slot: slot, Kind: kind, Payload: payload}
	j.events = append(j.events, ev)
	if over := len(j.events) - j.max; over > 0 {
		j.events = append([]Event(nil), j.events[over:]...)
	}
	subs := make([]*Subscription, 0, len(j.subs))
	for sub := range j.subs {
		subs = append(subs, sub)
	}
	sink := j.sink
	j.mu.Unlock()
	for _, sub := range subs {
		select {
		case sub.events <- ev:
		default:
			j.mu.Lock()
			j.dropped++
			j.mu.Unlock()
		}
	}
	if sink != nil {
		sink(ev)
	}
	return ev
}

// SetSink installs a callback invoked with every recorded event, after the
// event is stored and the subscribers are served. The sink runs on the
// recording goroutine without the journal lock held, so events reach it in
// order and a slow sink never blocks recording; a run uses it to append the
// journal to a file. Installing nil removes the sink.
func (j *Journal) SetSink(fn func(Event)) {
	if j == nil {
		return
	}
	j.mu.Lock()
	j.sink = fn
	j.mu.Unlock()
}

// Load restores saved events into the journal: they join the ring in order,
// the ring keeps its bound, and the numbering of new events continues after
// the last restored one. A run uses it to read a saved journal file at
// startup, so the interface shows the saved history next to the fresh events.
func (j *Journal) Load(events []Event) {
	if j == nil || len(events) == 0 {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, ev := range events {
		if ev.Seq > j.seq {
			j.seq = ev.Seq
		}
	}
	j.events = append(j.events, events...)
	if over := len(j.events) - j.max; over > 0 {
		j.events = append([]Event(nil), j.events[over:]...)
	}
}

// Snapshot returns a copy of the journal, oldest first.
func (j *Journal) Snapshot() []Event {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]Event(nil), j.events...)
}

// Dropped returns how many events were dropped for subscribers that lagged
// behind.
func (j *Journal) Dropped() int {
	if j == nil {
		return 0
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.dropped
}

// Subscribe returns a channel-based subscription for interfaces that follow
// the journal live. Events are delivered while they are recorded; a
// subscriber that reads slowly drops events instead of blocking the project.
func (j *Journal) Subscribe() *Subscription {
	if j == nil {
		return nil
	}
	sub := &Subscription{events: make(chan Event, subBuffer), journal: j}
	j.mu.Lock()
	j.subs[sub] = struct{}{}
	j.mu.Unlock()
	return sub
}

// Subscription receives journal events as they are recorded.
type Subscription struct {
	events  chan Event
	journal *Journal
	once    sync.Once
}

// C delivers the events as they are recorded, until Unsubscribe.
func (s *Subscription) C() <-chan Event { return s.events }

// Unsubscribe removes the subscription and closes its channel. It is safe to
// call more than once, and safe on a nil subscription.
func (s *Subscription) Unsubscribe() {
	if s == nil || s.journal == nil {
		return
	}
	s.once.Do(func() {
		s.journal.mu.Lock()
		delete(s.journal.subs, s)
		s.journal.mu.Unlock()
		close(s.events)
	})
}

// Format renders journal events as one line per event for the CLI: sequence,
// time, slot, kind, and the payload keys in sorted order. Newlines inside
// payload values are flattened so that one event stays one line. An empty
// journal renders as an empty string.
func Format(events []Event) string {
	if len(events) == 0 {
		return ""
	}
	var b strings.Builder
	for _, ev := range events {
		keys := make([]string, 0, len(ev.Payload))
		for k := range ev.Payload {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			value := strings.NewReplacer("\n", " ", "\r", " ").Replace(ev.Payload[k])
			parts = append(parts, k+"="+value)
		}
		fmt.Fprintf(&b, "#%d %s %s %s", ev.Seq, ev.Time.Format("15:04:05"), ev.Slot, ev.Kind)
		if len(parts) > 0 {
			b.WriteString(" " + strings.Join(parts, " "))
		}
		b.WriteByte('\n')
	}
	return b.String()
}
