package uiserver

import (
	"strings"
	"testing"
	"time"

	"agentum/internal/core"
	"agentum/internal/orchestr"
	"agentum/internal/tools/builtin"
)

// slotsWithTools returns the slot specifications of a single slot that offers
// the named pool tools.
func slotsWithTools(tools ...string) []orchestr.SlotSpec {
	return []orchestr.SlotSpec{{Role: "chat", Model: "demo", BudgetTokens: 10000, Tools: tools}}
}

// TestChatStreamsTheAnswer walks one question over the interface: the frames
// arrive in order, the answer is complete, and the tokens reach the accounting.
func TestChatStreamsTheAnswer(t *testing.T) {
	f := newFixture(t, nil, nil).withReplies(textEvents("раз ", "два"))

	status, body := f.post(t, "/api/chat", map[string]string{"slot": "chat", "prompt": "привет"})
	if status != 200 {
		t.Fatalf("status = %d, body = %s", status, body)
	}
	frames := parseSSE(t, body)
	ready, ok := find(frames, "ready")
	if !ok || ready.data["task"] == "" || ready.data["slot"] != "chat" {
		t.Fatalf("frames = %+v, want a ready frame with the task", frames)
	}
	var deltas []string
	for _, fr := range frames {
		if fr.event == "delta" {
			deltas = append(deltas, fr.data["text"])
		}
	}
	if strings.Join(deltas, "") != "раз два" {
		t.Errorf("deltas = %q", deltas)
	}
	done, ok := find(frames, "done")
	if !ok || done.data["result"] != "раз два" {
		t.Errorf("frames = %+v, want a done frame with the answer", frames)
	}
	if _, bad := find(frames, "error"); bad {
		t.Errorf("unexpected error frame: %+v", frames)
	}
	if got := f.provider.count(); got != 1 {
		t.Errorf("provider calls = %d, want 1", got)
	}

	status, body = f.get(t, "/api/usage")
	if status != 200 || !strings.Contains(body, `"model":"demo"`) || !strings.Contains(body, `"requests":1`) {
		t.Errorf("usage = %d %s", status, body)
	}
}

// TestChatRunsTools checks that a tool call of the model is reported to the
// interface and its result reaches the model.
func TestChatRunsTools(t *testing.T) {
	pool := core.NewToolRegistry()
	if err := pool.Register(builtin.NewEcho()); err != nil {
		t.Fatal(err)
	}
	f := newFixture(t, slotsWithTools("echo"), pool).withReplies(
		toolCallEvent("c1", "echo", `{"text":"привет"}`),
		textEvents("ответил"),
	)

	_, body := f.post(t, "/api/chat", map[string]string{"slot": "chat", "prompt": "позови инструмент"})
	frames := parseSSE(t, body)
	tool, ok := find(frames, "tool")
	if !ok || tool.data["name"] != "echo" {
		t.Fatalf("frames = %+v, want an echo tool frame", frames)
	}
	done, _ := find(frames, "done")
	if done.data["result"] != "ответил" {
		t.Errorf("done = %+v", done)
	}
	if f.provider.count() != 2 {
		t.Errorf("provider calls = %d, want 2", f.provider.count())
	}
}

// TestChatValidation covers the refused questions: an empty prompt, an unknown
// slot, and a body that is not an object.
func TestChatValidation(t *testing.T) {
	f := newFixture(t, nil, nil).withReplies(textEvents("ок"))
	for _, test := range []struct {
		name string
		body any
	}{
		{"пустой вопрос", map[string]string{"slot": "chat", "prompt": "   "}},
		{"чужой слот", map[string]string{"slot": "нет", "prompt": "привет"}},
		{"не объект", "строка"},
	} {
		t.Run(test.name, func(t *testing.T) {
			status, body := f.post(t, "/api/chat", test.body)
			if status != 400 {
				t.Fatalf("status = %d, want 400, body = %s", status, body)
			}
			if !strings.Contains(body, `"error"`) {
				t.Errorf("body = %s, want an error message", body)
			}
		})
	}
	if got := f.provider.count(); got != 0 {
		t.Errorf("the provider was called %d times for refused questions", got)
	}
}

// TestChatRefusesABusySlot keeps one question in flight and checks that a second
// one to the same slot is refused instead of interleaving the streams.
func TestChatRefusesABusySlot(t *testing.T) {
	f := newFixture(t, nil, nil).withReplies(textEvents("готово"))
	f.provider.gate = make(chan struct{})
	answered := make(chan string, 1)
	go func() {
		_, body := f.post(t, "/api/chat", map[string]string{"slot": "chat", "prompt": "первый"})
		answered <- body
	}()
	if !waitFor(func() bool {
		for _, task := range f.project.Tasks() {
			if task.Source == SourceChat {
				return true
			}
		}
		return false
	}) {
		t.Fatal("the first question never reached the slot")
	}
	status, body := f.post(t, "/api/chat", map[string]string{"slot": "chat", "prompt": "второй"})
	if status != 409 {
		t.Fatalf("status = %d, want 409, body = %s", status, body)
	}
	close(f.provider.gate)
	if body := <-answered; !strings.Contains(body, "event: done") {
		t.Errorf("first answer = %s", body)
	}
}

// waitFor polls a condition until it holds, so a test fails instead of hanging.
func waitFor(cond func() bool) bool {
	for i := 0; i < 500; i++ {
		if cond() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}
