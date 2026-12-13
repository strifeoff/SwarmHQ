package uiserver

// This file holds the notification endpoints and the watcher that turns the
// journal events into the system notifications: a task that finished, a task
// that failed, a question a role puts to the user, a budget that ran out, and
// a policy refusal. The watcher runs on the journal subscription, so the
// notifications appear even while the interface window has the focus.

import (
	"net/http"
	"strings"

	"agentum/internal/agentlog"
	"agentum/internal/notify"
)

// handleGetNotify returns the current notification config.
func (s *Server) handleGetNotify(w http.ResponseWriter, _ *http.Request) {
	if s.notifier == nil {
		writeError(w, http.StatusConflict, "уведомления недоступны в этом запуске")
		return
	}
	writeJSON(w, http.StatusOK, s.notifier.Config())
}

// handleSaveNotify applies and saves a new notification config.
func (s *Server) handleSaveNotify(w http.ResponseWriter, r *http.Request) {
	if s.notifier == nil {
		writeError(w, http.StatusConflict, "уведомления недоступны в этом запуске")
		return
	}
	var cfg notify.Config
	if !decodeJSON(w, r, &cfg) {
		return
	}
	if err := s.notifier.Set(cfg); err != nil {
		writeError(w, http.StatusInternalServerError, "не удалось сохранить: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.notifier.Config())
}

// notifyTestRequest is the body of /api/notify/test: the event whose
// notification and sound the user wants to preview; empty is a generic notice.
type notifyTestRequest struct {
	Event string `json:"event"`
}

// handleNotifyTest sends one test notification of the requested event right
// away, whatever the event toggles say, and plays the sound of that event, so
// the user can check the look and the per-event signal from the settings.
func (s *Server) handleNotifyTest(w http.ResponseWriter, r *http.Request) {
	if s.notifier == nil {
		writeError(w, http.StatusConflict, "уведомления недоступны в этом запуске")
		return
	}
	var req notifyTestRequest
	if r.ContentLength > 0 {
		if !decodeJSON(w, r, &req) {
			return
		}
	}
	s.notifier.Test(strings.TrimSpace(req.Event))
	writeJSON(w, http.StatusOK, map[string]string{"sent": "ok"})
}

// watchNotify follows the journal and sends a system notification for every
// event the config enables. It runs for the lifetime of the process: the
// subscription delivers events as they are recorded, and the notifier decides
// per event whether to speak.
func (s *Server) watchNotify() {
	if s.notifier == nil || s.journal == nil {
		return
	}
	sub := s.journal.Subscribe()
	go func() {
		for ev := range sub.C() {
			event, title, body := notifyFor(ev)
			if event == "" {
				continue
			}
			s.notifier.Notify(event, title, body)
		}
	}()
}

// notifyFor maps one journal event to a notification: the event name for the
// config toggle, the title, and the body. An empty event name means the event
// carries no notification.
func notifyFor(ev agentlog.Event) (event, title, body string) {
	role := ev.Slot
	if role == "" || role == confirmSlot {
		role = "агент"
	}
	switch ev.Kind {
	case agentlog.KindTaskDone:
		return notify.EventTaskDone, "Задача завершена", role + ": " + orDash(ev.Payload["result"])
	case agentlog.KindTaskFailed:
		return notify.EventTaskFail, "Задача не выполнена", role + ": " + orDash(ev.Payload["error"])
	case agentlog.KindTaskCancelled:
		return notify.EventCancelled, "Задача отменена", role
	case agentlog.KindUserQuestion:
		if ev.Payload["state"] != "pending" {
			return "", "", ""
		}
		return notify.EventQuestion, "Роль задаёт вопрос", ev.Payload["question"]
	case agentlog.KindCommandConfirm:
		if ev.Payload["state"] != "pending" {
			return "", "", ""
		}
		return notify.EventQuestion, "Нужно разрешение на команду", ev.Payload["command"]
	case agentlog.KindBudgetExceeded:
		return notify.EventBudget, "Исчерпан бюджет токенов",
			role + ": потрачено " + orDash(ev.Payload["spent"]) + " из " + orDash(ev.Payload["budget"])
	case agentlog.KindPolicyDenied:
		return notify.EventPolicy, "Политика данных отказала",
			orDash(ev.Payload["tool_or_provider"]) + ": " + orDash(ev.Payload["reason"])
	default:
		return "", "", ""
	}
}

// orDash renders an empty payload value as a dash, so the notification body
// never ends on nothing.
func orDash(text string) string {
	if text == "" {
		return "—"
	}
	return text
}
