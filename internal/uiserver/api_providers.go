package uiserver

// This file holds the structured provider and model endpoints behind the
// settings dialog: the form view the interface edits instead of raw JSON.
// The saved document is the settings file itself: the form state is encoded
// as settings JSON, validated with the resolver, and written atomically.

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"

	"agentum/internal/agentlog"
	"agentum/internal/providers/resolver"
)

// providersView is the payload of GET /api/providers: the settings file as
// the form edits it. Keys never travel in this view; only the hasApiKey flag
// tells the form that a key is stored locally.
type providersView struct {
	Path      string          `json:"path"`
	Model     string          `json:"model"`
	Default   string          `json:"default"`
	Providers []providerEntry `json:"providers"`
}

// providerEntry is one provider of the view: its settings plus the flag that
// a key is stored in the local keystore.
type providerEntry struct {
	resolver.ProviderConfig
	HasAPIKey bool `json:"hasApiKey"`
}

// readProviders parses the settings file into the structured view.
func (s *Server) readProviders() (providersView, error) {
	data, err := os.ReadFile(s.settings)
	if err != nil {
		return providersView{}, err
	}
	settings, err := resolver.ParseSettings(data)
	if err != nil {
		return providersView{}, err
	}
	view := providersView{Path: s.settings, Model: settings.Model(), Default: settings.Default()}
	for _, cfg := range settings.Providers() {
		hasKey := s.keystore != nil && s.keystore.Get(cfg.Name) != ""
		view.Providers = append(view.Providers, providerEntry{ProviderConfig: cfg, HasAPIKey: hasKey})
	}
	if view.Providers == nil {
		view.Providers = []providerEntry{}
	}
	return view, nil
}

// handleGetProviders returns the providers and models as the form edits them.
func (s *Server) handleGetProviders(w http.ResponseWriter, _ *http.Request) {
	if s.settings == "" {
		writeError(w, http.StatusConflict, "путь к настройкам неизвестен: редактирование недоступно")
		return
	}
	view, err := s.readProviders()
	if err != nil {
		writeError(w, http.StatusNotFound, "настройки не разобраны: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// providersRequest is the body of POST /api/providers: the whole form state.
// A provider may carry a raw API key (apiKey): it is stored in the local
// keystore, never in the settings file. An absent apiKey leaves the stored
// key alone; an empty one clears it. With restart the run restarts in its
// own contour right after the save, so the new providers take effect without
// a manual relaunch.
type providersRequest struct {
	// Model is the default model of the settings; an absent one keeps the
	// current value, so a form without the field never clears it.
	Model     *string        `json:"model,omitempty"`
	Providers []providerForm `json:"providers"`
	Restart   bool           `json:"restart,omitempty"`
}

// providerForm is one provider of the save request: its settings fields
// inline, plus the optional raw key.
type providerForm struct {
	resolver.ProviderConfig
	APIKey *string `json:"apiKey,omitempty"`
}

// settingsDoc is the JSON shape of the settings file, used to encode the
// saved form state.
type settingsDoc struct {
	MCP       json.RawMessage           `json:"mcpServers,omitempty"`
	Model     string                    `json:"model"`
	Providers []resolver.ProviderConfig `json:"providers"`
}

// handleSaveProviders saves the form state as the settings file: the document
// is encoded, validated with the resolver, and written atomically, so an
// invalid form never reaches the disk. Raw keys go to the local keystore.
func (s *Server) handleSaveProviders(w http.ResponseWriter, r *http.Request) {
	if s.settings == "" {
		writeError(w, http.StatusConflict, "путь к настройкам неизвестен: редактирование недоступно")
		return
	}
	var req providersRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Providers) == 0 {
		writeError(w, http.StatusBadRequest, "нужен хотя бы один провайдер")
		return
	}
	configs := make([]resolver.ProviderConfig, 0, len(req.Providers))
	for _, form := range req.Providers {
		configs = append(configs, form.ProviderConfig)
	}
	// An absent model keeps the current value of the file, so the form can drop
	// the field without clearing what a run relies on.
	model := ""
	if view, err := s.readProviders(); err == nil {
		model = view.Model
	}
	if req.Model != nil {
		model = strings.TrimSpace(*req.Model)
	}
	var old struct {
		MCP json.RawMessage `json:"mcpServers"`
	}
	if prev, readErr := os.ReadFile(s.settings); readErr == nil {
		if json.Unmarshal(prev, &old) != nil {
			writeError(w, 400, "Проверьте JSON настроек перед сохранением")
			return
		}
	}
	data, err := json.MarshalIndent(settingsDoc{
		MCP:       old.MCP,
		Model:     model,
		Providers: configs,
	}, "", "  ")
	if err != nil {
		writeError(w, http.StatusBadRequest, "настройки не собраны: "+err.Error())
		return
	}
	if _, err := resolver.ParseSettings(data); err != nil {
		writeError(w, http.StatusBadRequest, "настройки не разобраны: "+err.Error())
		return
	}
	if err := writeFileAtomic(s.settings, data); err != nil {
		writeError(w, http.StatusInternalServerError, "не удалось сохранить: "+err.Error())
		return
	}
	for _, form := range req.Providers {
		if form.APIKey == nil {
			continue
		}
		if s.keystore == nil {
			writeError(w, http.StatusConflict, "хранилище ключей недоступно")
			return
		}
		if err := s.keystore.Set(strings.TrimSpace(form.Name), strings.TrimSpace(*form.APIKey)); err != nil {
			writeError(w, http.StatusInternalServerError, "не удалось сохранить ключ: "+err.Error())
			return
		}
	}
	s.journal.Record(confirmSlot, agentlog.KindSettingsUpdated, map[string]string{"path": s.settings})
	note := "сохранено; провайдеры и модели применятся после перезапуска"
	if req.Restart && s.restart != nil {
		note = "сохранено; перезапуск…"
		s.restartSoon(s.contour)
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": s.settings, "note": note})
}
