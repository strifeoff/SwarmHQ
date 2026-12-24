package uiserver

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"agentum/internal/agentlog"
	"agentum/internal/core"
	"agentum/internal/orchestr"
	"agentum/internal/tools/builtin"
	"agentum/internal/workspace"
)

// statFile reports whether a path exists.
func statFile(path string) (os.FileInfo, error) { return os.Stat(path) }

// TestSlotsInfoAndTasks checks the state endpoints and the lifecycle of a
// background task.
func TestSlotsInfoAndTasks(t *testing.T) {
	pool := core.NewToolRegistry()
	if err := pool.Register(builtin.NewEcho()); err != nil {
		t.Fatal(err)
	}
	f := newFixture(t, []orchestr.SlotSpec{
		{Role: orchestr.OrchestratorRole, Model: "demo", BudgetTokens: 1000},
		{Role: "worker", Model: "demo", BudgetTokens: 1000, Tools: []string{"echo"}},
	}, pool)
	f.provider.replies = [][]core.StreamEvent{textEvents("работает")}

	status, body := f.get(t, "/api/info")
	if status != 200 {
		t.Fatalf("info status = %d", status)
	}
	for _, want := range []string{`"endpoint":"http://127.0.0.1:9/v1"`, `"workspace":"/tmp/demo"`, `"project":"тест"`, `"slots":2`, `"confirmations":false`, `"version":"dev"`, `"commit":"none"`, `"contour":"stable"`} {
		if !strings.Contains(body, want) {
			t.Errorf("info misses %s: %s", want, body)
		}
	}

	status, body = f.get(t, "/api/slots")
	if status != 200 {
		t.Fatalf("slots status = %d", status)
	}
	for _, want := range []string{`"role":"orchestrator"`, `"role":"worker"`, `"budget":1000`, `"tools":["echo"]`} {
		if !strings.Contains(body, want) {
			t.Errorf("slots miss %s: %s", want, body)
		}
	}

	status, body = f.post(t, "/api/spawn", map[string]string{"role": "worker", "prompt": "сделай"})
	if status != 202 || !strings.Contains(body, `"state":"running"`) {
		t.Fatalf("spawn = %d %s", status, body)
	}
	var spawned struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &spawned); err != nil || spawned.ID == "" {
		t.Fatalf("spawned = %s (%v)", body, err)
	}
	if _, body := f.get(t, "/api/slots"); !strings.Contains(body, spawned.ID) {
		t.Errorf("slots miss the task %s: %s", spawned.ID, body)
	}
	if status, _ := f.post(t, "/api/cancel", map[string]string{"id": spawned.ID}); status != 200 {
		t.Errorf("cancel status = %d", status)
	}
	if status, _ := f.post(t, "/api/cancel", map[string]string{"id": "нет"}); status != 404 {
		t.Errorf("cancelling an unknown task: status = %d", status)
	}
	if status, body := f.post(t, "/api/cancel", map[string]string{}); status != 200 || !strings.Contains(body, "all") {
		t.Errorf("cancel all = %d %s", status, body)
	}
}

// TestSpawnValidation covers the refused background tasks.
func TestSpawnValidation(t *testing.T) {
	f := newFixture(t, nil, nil).withReplies(textEvents("ок"))
	for _, body := range []any{
		map[string]string{"role": "", "prompt": "задача"},
		map[string]string{"role": "chat", "prompt": " "},
		map[string]string{"role": "нет", "prompt": "задача"},
	} {
		if status, _ := f.post(t, "/api/spawn", body); status != 400 {
			t.Errorf("spawn %v: status = %d, want 400", body, status)
		}
	}
}

// TestConfirmRunsAnApprovedCommand walks a run_command through the interface:
// the question is announced in the journal, the browser answers it, and only
// then the command runs — or does not, when it is refused.
func TestConfirmRunsAnApprovedCommand(t *testing.T) {
	for _, approved := range []bool{true, false} {
		name := "отклонена"
		if approved {
			name = "подтверждена"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			ws, err := workspace.NewLocalFS(dir)
			if err != nil {
				t.Fatal(err)
			}
			broker := NewBroker(nil)
			pool := core.NewToolRegistry()
			for _, tool := range builtin.NewTools(ws, broker.Ask) {
				if err := pool.Register(tool); err != nil {
					t.Fatal(err)
				}
			}
			f := newFixture(t, slotsWithTools("run_command"), pool)
			f.useConfirm(broker)
			f.provider.replies = [][]core.StreamEvent{
				toolCallEvent("c1", "run_command", `{"command":"echo hi > mark.txt"}`),
				textEvents("готово"),
			}

			answered := make(chan string, 1)
			go func() {
				_, body := f.post(t, "/api/chat", map[string]string{"slot": "chat", "prompt": "запусти"})
				answered <- body
			}()
			// The question waits on the event stream until the browser answers.
			var id string
			for _, ev := range f.journalEvents(t, agentlog.KindCommandConfirm) {
				if ev.Payload["state"] == "pending" {
					id = ev.Payload["id"]
					break
				}
			}
			if id == "" {
				t.Fatal("the confirmation question never reached the journal")
			}
			status, body := f.post(t, "/api/confirm", map[string]any{"id": id, "approved": approved})
			if status != 200 {
				t.Fatalf("confirm = %d %s", status, body)
			}
			if result := <-answered; !strings.Contains(result, "event: done") {
				t.Fatalf("answer = %s", result)
			}
			_, statErr := statFile(dir + "/mark.txt")
			if approved && statErr != nil {
				t.Errorf("the approved command did not run: %v", statErr)
			}
			if !approved && statErr == nil {
				t.Error("a refused command still ran")
			}
		})
	}
}

// TestConfirmValidation covers the refused answers: an empty identifier, a run
// without a confirmer at all, and a question that is no longer pending.
func TestConfirmValidation(t *testing.T) {
	f := newFixture(t, nil, nil)
	if status, body := f.post(t, "/api/confirm", map[string]any{"id": "", "approved": true}); status != 400 {
		t.Errorf("empty id: status = %d %s", status, body)
	}
	if status, body := f.post(t, "/api/confirm", map[string]any{"id": "c1", "approved": true}); status != 409 {
		t.Errorf("no confirmer: status = %d %s, want 409", status, body)
	}
	f.useConfirm(NewBroker(nil))
	if status, body := f.post(t, "/api/confirm", map[string]any{"id": "c1", "approved": true}); status != 404 {
		t.Errorf("unknown question: status = %d %s, want 404", status, body)
	}
}

// TestBrokerTimeout checks that a question nobody answers is refused by itself,
// so a forgotten dialog cannot leave the model waiting for ever.
func TestBrokerTimeout(t *testing.T) {
	broker := NewBroker(nil)
	broker.timeout = 20 * time.Millisecond
	approved, err := broker.Ask("ls -la")
	if approved || err == nil || !strings.Contains(err.Error(), "подтверждение") {
		t.Errorf("Ask() = %v, %v, want a timeout", approved, err)
	}
	if broker.Resolve("c1", true) {
		t.Error("resolved an expired question")
	}
}

// TestEventsStreamReplaysAndFollows checks that the event feed replays the
// journal and then carries the events as they are recorded.
func TestEventsStreamReplaysAndFollows(t *testing.T) {
	f := newFixture(t, nil, nil)
	f.journal.Record("chat", agentlog.KindTurnStart, map[string]string{"prompt": "старое"})

	f.provider.replies = [][]core.StreamEvent{textEvents("ответ")}
	answered := make(chan struct{})
	go func() {
		_, _ = f.post(t, "/api/chat", map[string]string{"slot": "chat", "prompt": "новое"})
		close(answered)
	}()
	events := f.journalEvents(t, agentlog.KindTokensUsed)
	var kinds []string
	sawReplay := false
	for _, ev := range events {
		kinds = append(kinds, ev.Kind)
		if ev.Kind == agentlog.KindTurnStart && ev.Payload["prompt"] == "новое" {
			sawReplay = true
		}
	}
	if !sawReplay {
		t.Errorf("the feed missed the new turn: %v", kinds)
	}
	if last := kinds[len(kinds)-1]; last != agentlog.KindTokensUsed {
		t.Errorf("kinds = %v, want the stream to end with the wanted event", kinds)
	}
	<-answered
}
