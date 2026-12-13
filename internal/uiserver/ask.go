package uiserver

// This file holds the questions a role puts to the user: the ask_user tool
// blocks here until the interface answers, and the answer becomes the tool
// result. Like the command confirmations the question is announced in the
// journal, so the page can show a dialog for it, and it expires instead of
// waiting forever.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"agentum/internal/agentlog"
)

// askTimeout is how long a question waits for the user's answer before it is
// given up on: longer than a command confirmation, since a person may be away.
const askTimeout = 10 * time.Minute

// Asker puts the questions of the roles to the user and carries the answers
// back. Ask blocks for as long as one question waits; Resolve delivers the
// answer given through the interface. *Asker satisfies builtin.AskFunc.
type Asker struct {
	journal *agentlog.Journal
	timeout time.Duration

	mu      sync.Mutex
	seq     int
	pending map[string]chan string
}

// NewAsker returns an asker recording its questions in the journal. A nil
// journal keeps the questions to itself.
func NewAsker(journal *agentlog.Journal) *Asker {
	return &Asker{journal: journal, timeout: askTimeout, pending: make(map[string]chan string)}
}

// Ask announces one question and blocks until the user answered or the question
// expired. The options are the ready answers the interface offers as buttons;
// they travel in the pending event and never restrict the answer, which may be
// any text. A role that asked for nothing it did not know gets the answer as
// its tool result.
func (a *Asker) Ask(question string, options []string) (string, error) {
	a.mu.Lock()
	a.seq++
	id := fmt.Sprintf("q%d", a.seq)
	answers := make(chan string, 1)
	a.pending[id] = answers
	a.mu.Unlock()
	a.announce(id, question, options, "pending")
	defer func() {
		a.mu.Lock()
		delete(a.pending, id)
		a.mu.Unlock()
	}()

	select {
	case answer := <-answers:
		a.announce(id, question, options, "answered")
		return answer, nil
	case <-time.After(a.timeout):
		a.announce(id, question, options, "timeout")
		return "", errors.New("ответ на вопрос не получен")
	}
}

// Resolve answers one pending question, reporting false when the identifier is
// unknown or the question has already been answered. The entry leaves the
// pending map right here, so a second answer for the same question cannot
// slip in before the waiting call wakes up.
func (a *Asker) Resolve(id, answer string) bool {
	a.mu.Lock()
	pending, ok := a.pending[id]
	if ok {
		delete(a.pending, id)
		pending <- answer
	}
	a.mu.Unlock()
	return ok
}

// announce records the state of one question in the journal, which is what the
// interface listens to. The options, when the question carries any, travel in
// the payload as a JSON array so the page can offer them as buttons.
func (a *Asker) announce(id, question string, options []string, state string) {
	if a.journal == nil {
		return
	}
	payload := map[string]string{
		"id": id, "question": clip(question, 500), "state": state,
	}
	if len(options) > 0 {
		if data, err := json.Marshal(options); err == nil {
			payload["options"] = string(data)
		}
	}
	a.journal.Record(confirmSlot, agentlog.KindUserQuestion, payload)
}

// answerRequest is the body of /api/answer: the question and the reply.
type answerRequest struct {
	ID     string `json:"id"`
	Answer string `json:"answer"`
}

// handleAnswer carries the user's reply to one pending question.
func (s *Server) handleAnswer(w http.ResponseWriter, r *http.Request) {
	if s.ask == nil {
		writeError(w, http.StatusConflict, "вопросы пользователю отключены")
		return
	}
	var req answerRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.ID = strings.TrimSpace(req.ID)
	if req.ID == "" {
		writeError(w, http.StatusBadRequest, "не указан идентификатор вопроса")
		return
	}
	if !s.ask.Resolve(req.ID, strings.TrimSpace(req.Answer)) {
		writeError(w, http.StatusNotFound, "вопрос уже закрыт или не найден: "+req.ID)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": req.ID, "state": "answered"})
}
