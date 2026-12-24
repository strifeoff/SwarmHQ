package uiserver

// This file holds the tool catalog endpoint: the tools the run offers, listed
// for the role editor's checkboxes. A role may toggle only the tools this run
// actually has — the workspace tools, the capability packs of the settings,
// and the internet tools every run carries. The task tools of the orchestrator
// are not here: the main role gets them automatically.

import (
	"net/http"
	"strings"

	"agentum/internal/core"
)

// toolInfo is one tool of the catalog as the interface shows it.
type toolInfo struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Internet    bool   `json:"internet"`
	Group       string `json:"group"`
}

// toolLabels are the plain Russian names of the tools the role editor shows.
// A tool without a label falls back to its name.
var toolLabels = map[string]string{
	"ask_user":       "Задать вопрос мне",
	"read_file":      "Читать файлы",
	"write_file":     "Писать файлы",
	"edit_file":      "Точечно править файлы",
	"list_dir":       "Смотреть список файлов",
	"search":         "Искать по файлам",
	"find_file":      "Искать файлы по имени",
	"run_command":    "Командная строка (терминал)",
	"run_background": "Команда в фоне",
	"command_output": "Вывод фоновой команды",
	"command_stop":   "Остановить фоновую команду",
	"git":            "Git (статус, дифф, коммиты)",
	"web_search":     "Искать в интернете",
	"web_fetch":      "Открывать страницы",
	"echo":           "Повторить текст (проверка)",
	// OS automation.
	"open_url":         "Открывать ссылку в системе",
	"run_applescript":  "AppleScript (macOS)",
	"run_powershell":   "PowerShell (Windows)",
	"run_shell_script": "Скрипт оболочки (sh/bash)",
	"notify":           "Уведомление на экране",
	// Browser.
	"browser_navigate":     "Браузер: открыть страницу",
	"browser_screenshot":   "Браузер: снимок страницы",
	"browser_extract_text": "Браузер: текст страницы",
	"browser_click":        "Браузер: клик по элементу",
	"browser_evaluate":     "Браузер: выполнить JS",
	// REAPER.
	"reaper_write_midi_track": "REAPER: MIDI-дорожка",
	"reaper_add_groove":       "REAPER: грув",
	"reaper_render":           "REAPER: рендер проекта",
	"reaper_osc_play":         "REAPER: OSC-команда",
	"reaper_osc_raw":          "REAPER: OSC (сырые байты)",
	// Screen.
	"screen_capture": "Снимок экрана",
}

// handleTools returns the catalog of the run's tool pool, sorted by name.
func (s *Server) handleTools(w http.ResponseWriter, _ *http.Request) {
	out := []toolInfo{}
	if s.pool != nil {
		for _, name := range s.pool.Names() {
			tool, ok := s.pool.Get(name)
			if !ok {
				continue
			}
			internet := false
			if it, ok := tool.(core.InternetTooler); ok {
				internet = it.Internet()
			}
			label, has := toolLabels[name]
			if !has {
				label = name
			}
			out = append(out, toolInfo{
				Name:        name,
				Label:       label,
				Description: tool.Description(),
				Internet:    internet,
				Group:       toolGroup(name),
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tools": out})
}

// toolGroup classifies a tool name for the editor's checkboxes.
func toolGroup(name string) string {
	switch name {
	case "ask_user":
		return "user"
	case "read_file", "write_file", "edit_file", "list_dir":
		return "files"
	case "search", "find_file":
		return "search"
	case "run_command", "run_background", "command_output", "command_stop", "git":
		return "commands"
	case "web_search", "web_fetch":
		return "web"
	case "open_url", "run_applescript", "run_powershell", "run_shell_script", "notify":
		return "os"
	}
	switch {
	case strings.HasPrefix(name, "browser_"):
		return "browser"
	case strings.HasPrefix(name, "reaper_"):
		return "reaper"
	case strings.HasPrefix(name, "screen_"):
		return "screen"
	default:
		return "other"
	}
}
