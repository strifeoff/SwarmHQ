package core

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// StreamKind classifies one fragment of a streamed completion.
type StreamKind int

const (
	// EventText carries a fragment of assistant text.
	EventText StreamKind = iota
	// EventToolCall carries a fragment of one tool call. Fragments of the same
	// call share Index: ID and Name arrive with the first fragment and
	// Arguments are appended by later ones.
	EventToolCall
	// EventDone closes a stream and reports why generation stopped.
	EventDone
	// EventToolResult reports the output of one executed tool call. The
	// session emits it after every tool runs; servers never send it, and the
	// accumulator ignores it.
	EventToolResult
)

// String names the kind for logs and tests.
func (k StreamKind) String() string {
	switch k {
	case EventText:
		return "text"
	case EventToolCall:
		return "tool_call"
	case EventDone:
		return "done"
	case EventToolResult:
		return "tool_result"
	default:
		return "unknown"
	}
}

// StreamEvent is one fragment of a streamed completion. Fields not used by Kind
// are empty.
type StreamEvent struct {
	Kind         StreamKind
	Text         string
	Index        int
	ID           string
	Name         string
	Arguments    string
	FinishReason string
	// Output carries the result of a tool call; it is only used by
	// EventToolResult.
	Output string
}

// ErrEmpty reports a stream that carried no fragments at all.
var ErrEmpty = errors.New("core: empty completion")

// Accumulator folds stream events into one assistant message. Fragments of a
// tool call may be split at any byte, including inside its arguments, so the
// accumulated text is only complete once the stream ended.
type Accumulator struct {
	content   strings.Builder
	fragments int
	calls     map[int]*ToolCall
}

// Add folds one event into the accumulator. It rejects a negative tool call
// index, a call that changes ID or Name halfway, and an unknown event kind.
func (a *Accumulator) Add(ev StreamEvent) error {
	switch ev.Kind {
	case EventText:
		a.content.WriteString(ev.Text)
		a.fragments++
	case EventToolCall:
		if ev.Index < 0 {
			return fmt.Errorf("core: tool call index %d is negative", ev.Index)
		}
		if a.calls == nil {
			a.calls = make(map[int]*ToolCall)
		}
		call := a.calls[ev.Index]
		if call == nil {
			call = &ToolCall{}
			a.calls[ev.Index] = call
		}
		if ev.ID != "" && call.ID != "" && call.ID != ev.ID {
			return fmt.Errorf("core: tool call %d changed ID from %q to %q", ev.Index, call.ID, ev.ID)
		}
		if ev.Name != "" && call.Name != "" && call.Name != ev.Name {
			return fmt.Errorf("core: tool call %d changed name from %q to %q", ev.Index, call.Name, ev.Name)
		}
		if call.ID == "" {
			call.ID = ev.ID
		}
		if call.Name == "" {
			call.Name = ev.Name
		}
		call.Arguments = append(call.Arguments, ev.Arguments...)
		a.fragments++
	case EventDone:
		// The reason belongs to the caller; there is nothing to fold.
	case EventToolResult:
		// Tool results are produced by the session, never by a server, so
		// the accumulator that folds server streams has nothing to do.
	default:
		return fmt.Errorf("core: unknown stream event kind %d", int(ev.Kind))
	}
	return nil
}

// Message returns the assistant message the events describe. Tool calls are
// ordered by index, their arguments are validated JSON objects, and a call the
// server sent without an ID gets a placeholder so that its result can be
// matched back later.
func (a *Accumulator) Message() (Message, error) {
	if a.fragments == 0 {
		return Message{}, ErrEmpty
	}
	reply := Message{Role: "assistant", Content: a.content.String()}
	if len(a.calls) == 0 {
		return reply, nil
	}
	indexes := make([]int, 0, len(a.calls))
	for index := range a.calls {
		indexes = append(indexes, index)
	}
	sort.Ints(indexes)
	reply.ToolCalls = make([]ToolCall, 0, len(indexes))
	for _, index := range indexes {
		call := *a.calls[index]
		args := bytes.TrimSpace(call.Arguments)
		if len(args) == 0 {
			args = json.RawMessage("{}")
		}
		if !json.Valid(args) {
			return Message{}, fmt.Errorf("core: tool %s: arguments are not valid JSON", call.Name)
		}
		call.Arguments = append(json.RawMessage(nil), args...)
		if call.ID == "" {
			call.ID = "call_" + strconv.Itoa(index) + "_" + randomSuffix()
		}
		reply.ToolCalls = append(reply.ToolCalls, call)
	}
	return reply, nil
}

// randomSuffix keeps a fallback tool call ID unique across the whole session:
// a server that sends no IDs of its own restarts the numbering with every
// reply, and the history would then carry duplicate tool_call_ids — which
// strict OpenAI-compatible servers (llama.cpp among them) refuse with a 400.
func randomSuffix() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
}
