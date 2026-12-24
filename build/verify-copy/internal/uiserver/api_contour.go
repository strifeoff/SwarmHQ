package uiserver

// This file holds the contour endpoint: the button in the interface asks for
// a restart in another contour, the switch is recorded in the journal, and
// the restart hook replaces the process once the answer has been sent. The
// state of a contour — journal, sessions, lock — belongs to one process, so
// a restart, not a live switch, is the honest mechanism here.

import (
	"net/http"
	"strings"
	"time"

	"agentum/internal/agentlog"
	"agentum/internal/state"
)

// restartDelay is how long the server waits after answering before the
// restart hook runs, so the answer reaches the page before the program goes.
var restartDelay = 250 * time.Millisecond

// contourRequest is the body of /api/contour: the contour to restart into.
type contourRequest struct {
	Contour string `json:"contour"`
}

// handleContour restarts the run in another contour. The name is sanitized
// into a single directory-name part; an empty name and the contour the run
// already lives in are refused, and a run without a restart hook refuses too.
// The switch is recorded in the journal of the contour being left.
func (s *Server) handleContour(w http.ResponseWriter, r *http.Request) {
	if s.restart == nil {
		writeError(w, http.StatusConflict, "перезапуск контура недоступен")
		return
	}
	var req contourRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Contour) == "" {
		writeError(w, http.StatusBadRequest, "не указан контур")
		return
	}
	contour := state.SanitizeContour(req.Contour)
	if contour == s.contour {
		writeError(w, http.StatusBadRequest, "запуск уже в контуре "+s.contour)
		return
	}
	s.journal.Record(confirmSlot, agentlog.KindContourSwitch, map[string]string{
		"from": s.contour,
		"to":   contour,
	})
	writeJSON(w, http.StatusOK, map[string]string{
		"contour": contour,
		"note":    "перезапуск в контуре " + contour + "…",
	})
	s.restartSoon(contour)
}

// restartSoon schedules the restart hook after a short delay, so the answer
// reaches the page before the program goes. A server without a hook simply
// does nothing: the page stays, and the user restarts the program by hand.
func (s *Server) restartSoon(contour string) {
	if s.restart == nil {
		return
	}
	go func() {
		time.Sleep(restartDelay)
		s.restart(contour)
	}()
}
