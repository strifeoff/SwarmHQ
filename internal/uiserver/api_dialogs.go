package uiserver

// This file holds the dialog endpoints: the list of chat dialogs the interface
// keeps. The list is the user's conversations, stored as one JSON file in the
// state directory of the contour so it survives a restart of the program and
// works the same in every kind of window. The server treats the list as
// opaque JSON — the interface owns its shape — and only checks that it is an
// array within the size bound, so a future change to the dialog format needs
// no change here.

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
)

// maxDialogsBytes bounds the dialog list the interface may store: a long
// conversation is still fine, but a runaway list is refused rather than written.
const maxDialogsBytes = 8 << 20

// dialogsRequest is the body of POST /api/dialogs: the whole dialog list.
type dialogsRequest struct {
	Dialogs json.RawMessage `json:"dialogs"`
}

// handleGetDialogs returns the stored dialog list. A missing file is an empty
// list, not an error: it is the first run of the contour.
func (s *Server) handleGetDialogs(w http.ResponseWriter, _ *http.Request) {
	if s.dialogs == "" {
		writeError(w, http.StatusConflict, "путь к диалогам неизвестен: сохранение недоступно")
		return
	}
	data, err := os.ReadFile(s.dialogs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			writeJSON(w, http.StatusOK, map[string]any{"dialogs": []any{}})
			return
		}
		writeError(w, http.StatusNotFound, "файл диалогов не читается: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(data)
}

// handleSaveDialogs validates and stores the dialog list. The body must carry
// a JSON array, and the file is replaced through a temporary one, so a failed
// write never leaves a half list behind. The state directory is created on
// demand, because the first save of a contour happens before any other state.
func (s *Server) handleSaveDialogs(w http.ResponseWriter, r *http.Request) {
	if s.dialogs == "" {
		writeError(w, http.StatusConflict, "путь к диалогам неизвестен: сохранение недоступно")
		return
	}
	var req dialogsRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Dialogs) == 0 {
		writeError(w, http.StatusBadRequest, "пустой список диалогов")
		return
	}
	if len(req.Dialogs) > maxDialogsBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "список диалогов слишком большой")
		return
	}
	// The list must be a JSON array; its elements are kept as they arrive, so
	// the interface owns the dialog shape.
	var list []json.RawMessage
	if err := json.Unmarshal(req.Dialogs, &list); err != nil {
		writeError(w, http.StatusBadRequest, "список диалогов не является массивом")
		return
	}
	data, err := json.Marshal(map[string]any{"dialogs": list})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "не удалось сохранить диалоги: "+err.Error())
		return
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(s.dialogs), 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, "не удалось создать каталог: "+err.Error())
		return
	}
	if err := writeFileAtomic(s.dialogs, data); err != nil {
		writeError(w, http.StatusInternalServerError, "не удалось сохранить диалоги: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
