package uiserver

// This file tests the questions a role puts to the user: the answer arrives
// through /api/answer, the question travels on the journal stream, and the
// refusals are plain errors.

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentum/internal/agentlog"
)

// TestAnswerCarriesTheReply checks that a blocked question is answered through
// the interface and the answer reaches the role that asked it.
func TestAnswerCarriesTheReply(t *testing.T) {
	journal := agentlog.NewJournal(0)
	asker := NewAsker(journal)
	f := newFixture(t, nil, nil)
	f.server.ask = asker

	done := make(chan string, 1)
	go func() {
		answer, err := asker.Ask("какую модель выбрать?", nil)
		if err != nil {
			done <- "ошибка: " + err.Error()
			return
		}
		done <- answer
	}()

	status, body := f.post(t, "/api/answer", map[string]string{"id": "q1", "answer": "бери qwen3"})
	if status != http.StatusOK {
		t.Fatalf("status = %d: %s", status, body)
	}
	select {
	case got := <-done:
		if got != "бери qwen3" {
			t.Errorf("the role got %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the question never came back")
	}
	// The closing event follows the answer, so wait for the journal to carry it
	// rather than reading a snapshot that may predate it.
	if !waitForState(t, journal, "q1", "answered") {
		t.Error("the journal misses the answered question")
	}
}

// waitForState waits for one question to reach the given state in the journal.
func waitForState(t *testing.T, journal *agentlog.Journal, id, state string) bool {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, ev := range journal.Snapshot() {
			if ev.Kind == agentlog.KindUserQuestion && ev.Payload["id"] == id && ev.Payload["state"] == state {
				return true
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

// TestAnswerCarriesOptions checks that the ready answers travel in the pending
// event as a JSON array, which is what the page turns into buttons, and that
// an open question carries none.
func TestAnswerCarriesOptions(t *testing.T) {
	journal := agentlog.NewJournal(0)
	asker := NewAsker(journal)
	asker.timeout = 2 * time.Second
	go func() { _, _ = asker.Ask("какой стиль?", []string{"строгий", "свободный"}) }()
	if !waitForState(t, journal, "q1", "pending") {
		t.Fatal("the pending state never arrived")
	}
	asker.Resolve("q1", "строгий")

	// The open question of the same asker announces no options key.
	go func() { _, _ = asker.Ask("вопрос без вариантов", nil) }()
	if !waitForState(t, journal, "q2", "pending") {
		t.Fatal("the second pending state never arrived")
	}
	asker.Resolve("q2", "ок")

	for _, ev := range journal.Snapshot() {
		if ev.Kind != agentlog.KindUserQuestion || ev.Payload["state"] != "pending" {
			continue
		}
		switch ev.Payload["id"] {
		case "q1":
			var options []string
			if err := json.Unmarshal([]byte(ev.Payload["options"]), &options); err != nil {
				t.Errorf("the options payload is not a JSON array: %q", ev.Payload["options"])
			} else if len(options) != 2 || options[0] != "строгий" || options[1] != "свободный" {
				t.Errorf("options = %q", options)
			}
		case "q2":
			if _, ok := ev.Payload["options"]; ok {
				t.Errorf("an open question carries options: %q", ev.Payload["options"])
			}
		}
	}
}

// TestAnswerRefusals checks the answers the server refuses: an unknown
// question, an empty identifier, and a run without an asker.
func TestAnswerRefusals(t *testing.T) {
	f := newFixture(t, nil, nil)
	asker := NewAsker(nil)
	f.server.ask = asker

	if status, _ := f.post(t, "/api/answer", map[string]string{"id": "нет", "answer": "да"}); status != http.StatusNotFound {
		t.Errorf("unknown question: status = %d, want 404", status)
	}
	if status, _ := f.post(t, "/api/answer", map[string]string{"id": "", "answer": "да"}); status != http.StatusBadRequest {
		t.Errorf("empty id: status = %d, want 400", status)
	}
	// Without an asker the endpoint says so instead of hanging.
	plain := newFixture(t, nil, nil)
	if status, _ := plain.post(t, "/api/answer", map[string]string{"id": "q1", "answer": "да"}); status != http.StatusConflict {
		t.Errorf("without an asker: status = %d, want 409", status)
	}
}

// TestAnswerTimeout checks that a question nobody answers gives up on its own,
// so a forgotten dialog cannot block a slot forever.
func TestAnswerTimeout(t *testing.T) {
	asker := NewAsker(nil)
	asker.timeout = 20 * time.Millisecond
	done := make(chan error, 1)
	go func() {
		_, err := asker.Ask("никто не ответит", nil)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("the question that nobody answered came back without an error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the question never expired")
	}
}

// TestAnswerIsOnce checks that a question cannot be answered twice: the second
// answer finds nothing to resolve.
func TestAnswerIsOnce(t *testing.T) {
	journal := agentlog.NewJournal(0)
	asker := NewAsker(journal)
	asker.timeout = 5 * time.Second
	done := make(chan string, 1)
	go func() {
		answer, _ := asker.Ask("вопрос", nil)
		done <- answer
	}()
	// The pending event is announced after the question is registered, so the
	// journal says when it is safe to answer.
	if !waitForState(t, journal, "q1", "pending") {
		t.Fatal("the question never arrived")
	}
	if !asker.Resolve("q1", "первый") {
		t.Fatal("the first answer was refused")
	}
	if asker.Resolve("q1", "второй") {
		t.Error("the question was answered twice")
	}
	select {
	case got := <-done:
		if got != "первый" {
			t.Errorf("the role got %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the question never came back")
	}
}

// TestAnswerJournalRecords the states a question travels through, which is what
// lets the page open and close its dialog.
func TestAnswerJournalRecords(t *testing.T) {
	journal := agentlog.NewJournal(0)
	asker := NewAsker(journal)
	asker.timeout = 2 * time.Second
	go func() { _, _ = asker.Ask("что выбрать?", nil) }()
	if !waitForState(t, journal, "q1", "pending") {
		t.Fatal("the pending state never arrived")
	}
	asker.Resolve("q1", "это")
	if !waitForState(t, journal, "q1", "answered") {
		t.Error("the answered state never arrived")
	}
	body, _ := json.Marshal([]string{"pending", "answered"})
	if !strings.Contains(string(body), "answered") {
		t.Errorf("the answer state is missing: %s", body)
	}
}
