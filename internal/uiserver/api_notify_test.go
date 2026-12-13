package uiserver

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"agentum/internal/agentlog"
	"agentum/internal/notify"
)

// TestNotifyEndpoints checks the config round trip through the API and the
// test notification: the config saves, comes back, and the endpoints refuse
// when the run has no notifier.
func TestNotifyEndpoints(t *testing.T) {
	f := newFixture(t, nil, nil)
	path := filepath.Join(t.TempDir(), "notify.json")
	f.server.notifier = notify.New(path)

	status, body := f.get(t, "/api/notify")
	if status != 200 {
		t.Fatalf("GET status = %d: %s", status, body)
	}
	var cfg notify.Config
	if err := json.Unmarshal([]byte(body), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg != notify.Default() {
		t.Errorf("GET = %+v, want the default", cfg)
	}

	cfg.Sounds = notify.Events{}
	cfg.Events.Question = false
	status, body = f.post(t, "/api/notify", cfg)
	if status != 200 {
		t.Fatalf("POST status = %d: %s", status, body)
	}
	back, err := notify.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if back != cfg {
		t.Errorf("the saved config = %+v, want %+v", back, cfg)
	}

	// The test notification goes out whatever the toggles say, for a named
	// event and for the generic one.
	status, body = f.post(t, "/api/notify/test", map[string]string{"event": "task_done"})
	if status != 200 {
		t.Fatalf("test status = %d: %s", status, body)
	}
	status, body = f.post(t, "/api/notify/test", map[string]string{})
	if status != 200 {
		t.Fatalf("generic test status = %d: %s", status, body)
	}

	// Without a notifier the endpoints refuse.
	plain := newFixture(t, nil, nil)
	for _, path := range []string{"/api/notify"} {
		if status, _ := plain.get(t, path); status != http.StatusConflict {
			t.Errorf("GET %s without a notifier: status = %d", path, status)
		}
	}
	if status, _ := plain.post(t, "/api/notify", notify.Default()); status != http.StatusConflict {
		t.Errorf("POST without a notifier: status = %d", status)
	}
	if status, _ := plain.post(t, "/api/notify/test", map[string]string{}); status != http.StatusConflict {
		t.Errorf("test without a notifier: status = %d", status)
	}
}

// TestNotifyForMapping checks the journal event to notification mapping: the
// task events, the pending questions, the budget, and the policy; the closing
// events and the noise stay silent.
func TestNotifyForMapping(t *testing.T) {
	cases := []struct {
		ev    agentlog.Event
		event string
	}{
		{agentlog.Event{Slot: "dev", Kind: agentlog.KindTaskDone, Payload: map[string]string{"result": "готово"}}, notify.EventTaskDone},
		{agentlog.Event{Slot: "dev", Kind: agentlog.KindTaskFailed, Payload: map[string]string{"error": "сбой"}}, notify.EventTaskFail},
		{agentlog.Event{Slot: "dev", Kind: agentlog.KindTaskCancelled}, notify.EventCancelled},
		{agentlog.Event{Slot: "ui", Kind: agentlog.KindUserQuestion, Payload: map[string]string{"state": "pending", "question": "? "}}, notify.EventQuestion},
		{agentlog.Event{Slot: "ui", Kind: agentlog.KindCommandConfirm, Payload: map[string]string{"state": "pending", "command": "ls"}}, notify.EventQuestion},
		{agentlog.Event{Slot: "dev", Kind: agentlog.KindBudgetExceeded, Payload: map[string]string{"spent": "10", "budget": "9"}}, notify.EventBudget},
		{agentlog.Event{Slot: "dev", Kind: agentlog.KindPolicyDenied, Payload: map[string]string{"tool_or_provider": "cloud", "reason": "запрещено"}}, notify.EventPolicy},
		// The noise stays silent.
		{agentlog.Event{Slot: "ui", Kind: agentlog.KindUserQuestion, Payload: map[string]string{"state": "answered"}}, ""},
		{agentlog.Event{Slot: "ui", Kind: agentlog.KindCommandConfirm, Payload: map[string]string{"state": "denied"}}, ""},
		{agentlog.Event{Slot: "dev", Kind: agentlog.KindTurnStart}, ""},
		{agentlog.Event{Slot: "dev", Kind: agentlog.KindTokensUsed}, ""},
	}
	for _, c := range cases {
		event, _, _ := notifyFor(c.ev)
		if event != c.event {
			t.Errorf("notifyFor(%s) = %q, want %q", c.ev.Kind, event, c.event)
		}
	}
	// The question bodies carry the text the user needs to see.
	_, _, body := notifyFor(agentlog.Event{Slot: "ui", Kind: agentlog.KindUserQuestion,
		Payload: map[string]string{"state": "pending", "question": "какой файл править?"}})
	if !strings.Contains(body, "какой файл") {
		t.Errorf("the question body lost the text: %q", body)
	}
}
