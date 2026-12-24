package uiserver

// This file holds the display preferences behind the «Оформление» settings
// tab: the interface scale, the font size, and the UI and code fonts. They
// live in a small JSON file in the state directory, shared by the contours,
// like the notification config; no secret is involved here.

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
)

// Appearance is the display preference: the scale of the whole interface,
// the font size in pixels, and the keys of the UI and the code fonts. The
// zero value is the default look; the server clamps and falls back on save.
type Appearance struct {
	Scale    float64 `json:"scale"`    // 0.75..1.5, 1 is the design scale
	FontSize int     `json:"fontSize"` // 10..20 px
	FontUI   string  `json:"fontUI"`   // key of the UI font
	FontCode string  `json:"fontCode"` // key of the code font
}

// DefaultAppearance is the look the interface ships with.
func DefaultAppearance() Appearance {
	return Appearance{Scale: 1, FontSize: 13, FontUI: "mono", FontCode: "menlo"}
}

// fontUIKeys and fontCodeKeys are the font keys the server accepts; the
// interface maps the keys to real families, the file only stores the key, so
// no CSS ever rides through this endpoint.
var (
	fontUIKeys   = map[string]bool{"mono": true, "system": true, "georgia": true, "times": true, "arial": true, "verdana": true, "trebuchet": true, "courier": true}
	fontCodeKeys = map[string]bool{"menlo": true, "mono": true, "monaco": true, "courier": true, "consolas": true}
)

// Normalize clamps every value into its allowed range and replaces an
// unknown font key with the default, so a hand-edited file cannot break the
// interface.
func (a Appearance) Normalize() Appearance {
	out := DefaultAppearance()
	switch {
	case a.Scale <= 0:
		out.Scale = 1
	case a.Scale < 0.75:
		out.Scale = 0.75
	case a.Scale > 1.5:
		out.Scale = 1.5
	default:
		out.Scale = a.Scale
	}
	switch {
	case a.FontSize < 10:
		out.FontSize = 13
	case a.FontSize > 20:
		out.FontSize = 20
	default:
		out.FontSize = a.FontSize
	}
	if fontUIKeys[a.FontUI] {
		out.FontUI = a.FontUI
	} else {
		out.FontUI = "mono"
	}
	if fontCodeKeys[a.FontCode] {
		out.FontCode = a.FontCode
	} else {
		out.FontCode = "menlo"
	}
	return out
}

// handleAppearance serves GET and POST /api/appearance: the display
// preference of the run. Without a file it answers the default; a POST
// normalizes the body and writes it atomically.
func (s *Server) handleAppearance(w http.ResponseWriter, r *http.Request) {
	if s.appearancePath == "" {
		writeJSON(w, http.StatusOK, DefaultAppearance())
		return
	}
	if r.Method == http.MethodPost {
		var body Appearance
		if !decodeJSON(w, r, &body) {
			return
		}
		data, err := json.MarshalIndent(body.Normalize(), "", "  ")
		if err != nil {
			writeError(w, http.StatusInternalServerError, "не удалось собрать оформление: "+err.Error())
			return
		}
		if err := os.MkdirAll(filepath.Dir(s.appearancePath), 0o700); err != nil {
			writeError(w, http.StatusInternalServerError, "не удалось создать каталог: "+err.Error())
			return
		}
		// A temporary file in the same directory keeps a failed write from
		// leaving a half file behind, like every other settings write.
		tmp := s.appearancePath + ".tmp"
		if err := os.WriteFile(tmp, data, 0o600); err != nil {
			writeError(w, http.StatusInternalServerError, "не удалось сохранить оформление: "+err.Error())
			return
		}
		if err := os.Rename(tmp, s.appearancePath); err != nil {
			writeError(w, http.StatusInternalServerError, "не удалось заменить файл оформления: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"note": "сохранено", "appearance": json.RawMessage(data)})
		return
	}
	data, err := os.ReadFile(s.appearancePath)
	if err != nil {
		writeJSON(w, http.StatusOK, DefaultAppearance())
		return
	}
	var a Appearance
	if err := json.Unmarshal(data, &a); err != nil {
		writeJSON(w, http.StatusOK, DefaultAppearance())
		return
	}
	writeJSON(w, http.StatusOK, a.Normalize())
}
