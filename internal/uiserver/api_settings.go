package uiserver

// This file holds the settings endpoints: reading and saving the settings
// file the run started from, and switching the model of one slot without a
// restart. The settings file carries no secret — an API key is named by an
// environment variable, never written here — so the interface may show it as
// is; a saved file takes effect with the next start, while a model switch is
// live.

import (
	"net/http"
	"os"
	"strings"

	"agentum/internal/agentlog"
	"agentum/internal/core"
	"agentum/internal/mcp"
	"agentum/internal/providers/resolver"
	"agentum/internal/roles"
)

// handleGetSettings returns the current content of the settings file. A run
// started without a known settings path reports that editing is unavailable.
func (s *Server) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	if s.settings == "" {
		writeError(w, http.StatusConflict, "путь к настройкам неизвестен: редактирование недоступно")
		return
	}
	data, err := os.ReadFile(s.settings)
	if err != nil {
		writeError(w, http.StatusNotFound, "файл настроек не читается: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": s.settings, "text": string(data)})
}

// settingsRequest is the body of /api/settings: the whole new file content.
// With restart the run restarts in its own contour right after the save.
type settingsRequest struct {
	Text    string `json:"text"`
	Restart bool   `json:"restart,omitempty"`
}

// handleSaveSettings validates and saves the settings file. The content must
// parse as settings before anything is written, and the file is replaced
// through a temporary one in the same directory, so a failed write never
// leaves a half file behind. The new providers and models take effect with
// the next start of the program.
func (s *Server) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	if s.settings == "" {
		writeError(w, http.StatusConflict, "путь к настройкам неизвестен: редактирование недоступно")
		return
	}
	var req settingsRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	text := []byte(req.Text)
	if len(text) == 0 {
		writeError(w, http.StatusBadRequest, "пустые настройки")
		return
	}
	if _, err := resolver.ParseSettings(text); err != nil {
		writeError(w, http.StatusBadRequest, "настройки не разобраны: "+err.Error())
		return
	}
	if _, err := mcp.ParseServers(text); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if err := writeFileAtomic(s.settings, text); err != nil {
		writeError(w, http.StatusInternalServerError, "не удалось сохранить: "+err.Error())
		return
	}
	s.journal.Record(confirmSlot, agentlog.KindSettingsUpdated, map[string]string{"path": s.settings})
	note := "сохранено; провайдеры и модели применятся после перезапуска"
	if req.Restart && s.restart != nil {
		note = "сохранено; перезапуск…"
		s.restartSoon(s.contour)
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"path": s.settings,
		"note": note,
	})
}

// useRequest is the body of /api/use: the slot and the new model reference.
type useRequest struct {
	Role  string `json:"role"`
	Model string `json:"model"`
}

// handleUse switches the model of one slot. The reference must resolve and
// the data policy of the project is checked again by the slot, so a forbidden
// provider is refused; the switch is live, without a restart. In the chat mode
// the picked model is also written into the role file, so the choice survives
// a restart of the run or of the program: the provider and the model the user
// picked come back with the next start instead of falling back to the old one.
// In the project mode the specification owns the roles, and the switch lives
// in the slot alone. The switch is applied to the running slot, and SetRoles
// carries the same model forward when the team is re-applied, so a live switch
// and the role file never disagree.
func (s *Server) handleUse(w http.ResponseWriter, r *http.Request) {
	var req useRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Role = strings.TrimSpace(req.Role)
	req.Model = strings.TrimSpace(req.Model)
	switch {
	case req.Role == "":
		writeError(w, http.StatusBadRequest, "не указана роль слота")
		return
	case req.Model == "":
		writeError(w, http.StatusBadRequest, "не указана модель")
		return
	}
	slot, ok := s.project.Slot(req.Role)
	if !ok {
		writeError(w, http.StatusBadRequest, "нет такого слота: "+req.Role)
		return
	}
	if err := slot.SetModel(req.Model); err != nil {
		writeError(w, http.StatusBadRequest, describe(err))
		return
	}
	// The memory of the switch is best-effort: the live switch already stands,
	// and a file that cannot be read or written simply keeps the old value.
	if s.roles != "" {
		s.rememberRoleModel(req.Role, slot.Model())
	}
	s.journal.Record(req.Role, agentlog.KindModelChanged, map[string]string{"model": req.Model})
	writeJSON(w, http.StatusOK, map[string]string{"role": req.Role, "model": slot.Model()})
}

// reasoningRequest is the body of /api/reasoning: the slot and the new
// reasoning effort ("", "minimal", "low", "medium", "high").
type reasoningRequest struct {
	Role      string `json:"role"`
	Reasoning string `json:"reasoning"`
}

// handleReasoning switches the reasoning effort of one slot, live and without
// a restart: the effort rides the request context of every following answer.
// In the chat mode the picked effort is also written into the role file, so
// the choice survives a restart like the model switch does.
func (s *Server) handleReasoning(w http.ResponseWriter, r *http.Request) {
	var req reasoningRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Role = strings.TrimSpace(req.Role)
	req.Reasoning = strings.TrimSpace(req.Reasoning)
	switch {
	case req.Role == "":
		writeError(w, http.StatusBadRequest, "не указана роль слота")
		return
	case !core.ValidReasoning(req.Reasoning):
		writeError(w, http.StatusBadRequest, "неизвестное усилие рассуждения: "+req.Reasoning)
		return
	}
	slot, ok := s.project.Slot(req.Role)
	if !ok {
		writeError(w, http.StatusBadRequest, "нет такого слота: "+req.Role)
		return
	}
	if req.Reasoning == "none" && !s.localReasoning(slot.Model()) {
		writeError(w, http.StatusBadRequest, "Без рассуждений доступно только для прямого подключения к локальной модели")
		return
	}
	if err := slot.SetReasoning(req.Reasoning); err != nil {
		writeError(w, http.StatusBadRequest, describe(err))
		return
	}
	// The memory of the switch is best-effort, like the model one.
	if s.roles != "" {
		s.rememberRoleReasoning(req.Role, req.Reasoning)
	}
	s.journal.Record(req.Role, agentlog.KindModelChanged, map[string]string{"reasoning": req.Reasoning})
	writeJSON(w, http.StatusOK, map[string]string{"role": req.Role, "reasoning": slot.Reasoning()})
}

// rememberRoleReasoning writes the reasoning effort of one role into the role
// file of the chat mode, next to the model the same switch remembers.
func (s *Server) rememberRoleReasoning(role, effort string) {
	doc, err := roles.Load(s.roles)
	if err != nil {
		return
	}
	found := false
	for i := range doc.Roles {
		if doc.Roles[i].Name == role {
			doc.Roles[i].Reasoning = effort
			found = true
			break
		}
	}
	if !found {
		return
	}
	_ = roles.Save(s.roles, doc)
}

// rememberRoleModel writes the running model of one role back into the role
// file of the chat mode, so a restart keeps the provider and the model the
// user picked. A role missing from the file — a slot without a card — is left
// alone: the file only carries the cards the user owns.
func (s *Server) rememberRoleModel(role, model string) {
	doc, err := roles.Load(s.roles)
	if err != nil {
		return
	}
	found := false
	for i := range doc.Roles {
		if doc.Roles[i].Name == role {
			doc.Roles[i].Model = model
			found = true
			break
		}
	}
	if !found {
		return
	}
	_ = roles.Save(s.roles, doc)
}

// writeFileAtomic replaces the file with the new content through a temporary
// file in the same directory, so readers never see a half written file.
func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
