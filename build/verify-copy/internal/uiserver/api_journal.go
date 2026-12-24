package uiserver

// This file holds the per-slot journal endpoint: the events of one role in
// order, so the interface can open the work of a role and see what it has
// already done instead of waiting for the live stream to carry it. The live
// part arrives on /api/events; this is the history behind it.

import (
	"net/http"
	"strconv"
	"strings"

	"agentum/internal/agentlog"
)

const (
	// journalLimit is how many events the endpoint returns when no limit is
	// asked for.
	journalLimit = 200
	// maxJournalLimit bounds the limit a request may ask for, so the payload
	// stays small.
	maxJournalLimit = 1000
)

// journalResponse is the payload of GET /api/journal.
type journalResponse struct {
	// Slot is the role the events belong to, empty for the whole run.
	Slot string `json:"slot"`
	// Events are the oldest first, so the caller renders them in order.
	Events []agentlog.Event `json:"events"`
}

// handleJournal returns the journal of one role, or of the whole run when no
// slot is named. Only the newest limit events are answered, oldest first.
func (s *Server) handleJournal(w http.ResponseWriter, r *http.Request) {
	slot := strings.TrimSpace(r.URL.Query().Get("slot"))
	limit := journalLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		asked, err := strconv.Atoi(raw)
		if err != nil || asked <= 0 {
			writeError(w, http.StatusBadRequest, "некорректный лимит")
			return
		}
		if asked > maxJournalLimit {
			asked = maxJournalLimit
		}
		limit = asked
	}
	mine := make([]agentlog.Event, 0, limit)
	for _, ev := range s.journal.Snapshot() {
		if slot != "" && ev.Slot != slot {
			continue
		}
		mine = append(mine, ev)
	}
	writeJSON(w, http.StatusOK, journalResponse{Slot: slot, Events: tail(mine, limit)})
}
