package uiserver

// This file holds the command permission endpoints: the list of command
// patterns the user allowed once and for all. Adding a pattern makes every
// matching command run without a confirmation dialog; removing one brings
// the dialog back. The list is shared with the run itself: the same
// permissions.List instance backs the approval wrapper of the tools, so a
// change here takes effect immediately, without a restart.

import (
	"net/http"
	"strings"

	"agentum/internal/agentlog"
)

// handlePermissions returns the current list and the file it lives in.
func (s *Server) handlePermissions(w http.ResponseWriter, _ *http.Request) {
	if s.perms == nil {
		writeError(w, http.StatusConflict, "список прав недоступен: у запуска нет хранилища")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":     s.perms.Path(),
		"patterns": s.perms.Patterns(),
	})
}

// permissionsRequest is the body of /api/permissions: the action (add or
// remove) and the pattern it applies to.
type permissionsRequest struct {
	Action  string `json:"action"`
	Pattern string `json:"pattern"`
}

// handlePermissions changes the list: a pattern is added or removed and the
// change is journaled, so the event feed shows what the user allowed.
func (s *Server) handlePermissionsEdit(w http.ResponseWriter, r *http.Request) {
	if s.perms == nil {
		writeError(w, http.StatusConflict, "список прав недоступен: у запуска нет хранилища")
		return
	}
	var req permissionsRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Pattern = strings.TrimSpace(req.Pattern)
	var err error
	switch strings.TrimSpace(req.Action) {
	case "add":
		err = s.perms.Add(req.Pattern)
	case "remove":
		err = s.perms.Remove(req.Pattern)
	default:
		writeError(w, http.StatusBadRequest, "неизвестное действие: нужно add или remove")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.journal.Record(confirmSlot, agentlog.KindPermissionsUpdated, map[string]string{
		"action":  strings.TrimSpace(req.Action),
		"pattern": req.Pattern,
	})
	writeJSON(w, http.StatusOK, map[string]any{"patterns": s.perms.Patterns()})
}
