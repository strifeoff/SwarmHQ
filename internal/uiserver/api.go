package uiserver

// This file holds the state endpoints of the JSON API — what the run is, what
// the slots hold, what the tokens cost — and the serving of the embedded front
// end. Everything else of the API lives in api_work.go.

import (
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
)

// infoResponse describes the run behind the interface.
type infoResponse struct {
	Foundation    bool   `json:"foundation"`
	Endpoint      string `json:"endpoint"`
	Workspace     string `json:"workspace"`
	Project       string `json:"project"`
	Slots         int    `json:"slots"`
	Main          string `json:"main"`
	Confirmations bool   `json:"confirmations"`
	Version       string `json:"version"`
	Commit        string `json:"commit"`
	Contour       string `json:"contour"`
}

// handleInfo reports what the run is: the provider endpoint, the workspace root,
// whether commands are confirmed in the browser, and the build stamp.
func (s *Server) handleInfo(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, infoResponse{
		Foundation:    s.foundation != nil,
		Endpoint:      s.endpoint,
		Workspace:     s.workspace,
		Project:       s.runName,
		Slots:         len(s.project.Roles()),
		Main:          s.mainRole(),
		Confirmations: s.confirm != nil,
		Version:       s.version,
		Commit:        s.commit,
		Contour:       s.contour,
	})
}

// slotView is one slot as the interface shows it.
type slotView struct {
	Role    string   `json:"role"`
	Model   string   `json:"model"`
	Budget  int      `json:"budget"`
	Spent   int      `json:"spent"`
	Tools   []string `json:"tools"`
	Running string   `json:"running"`
	Busy    bool     `json:"busy"`
}

// taskView is one task of the project as the interface shows it.
type taskView struct {
	Model    string `json:"model,omitempty"`
	ID       string `json:"id"`
	Role     string `json:"role"`
	Source   string `json:"source"`
	Prompt   string `json:"prompt"`
	State    string `json:"state"`
	Result   string `json:"result,omitempty"`
	Artifact string `json:"artifact,omitempty"`
	Error    string `json:"error,omitempty"`
}

// slotsResponse is the payload of /api/slots.
type slotsResponse struct {
	Slots []slotView `json:"slots"`
	Tasks []taskView `json:"tasks"`
}

// handleSlots reports the slots of the project and the tasks they hold, newest
// tasks last. The prompts and the results are clipped so that the payload stays
// small during a long run.
func (s *Server) handleSlots(w http.ResponseWriter, _ *http.Request) {
	out := slotsResponse{Slots: []slotView{}, Tasks: []taskView{}}
	for _, role := range s.project.Roles() {
		slot, ok := s.project.Slot(role)
		if !ok {
			continue
		}
		running := slot.RunningTask()
		out.Slots = append(out.Slots, slotView{
			Role:    slot.Role(),
			Model:   slot.Model(),
			Budget:  slot.Budget(),
			Spent:   slot.Spent(),
			Tools:   slot.Tools(),
			Running: running,
			Busy:    running != "",
		})
	}
	tasks := s.project.Tasks()
	if over := len(tasks) - maxTasks; over > 0 {
		tasks = tasks[over:]
	}
	for _, task := range tasks {
		out.Tasks = append(out.Tasks, taskView{
			Model:    task.Model,
			ID:       task.ID,
			Role:     task.Role,
			Source:   task.Source,
			Prompt:   clip(task.Prompt, 200),
			State:    task.State(),
			Result:   clip(task.Result(), 400),
			Artifact: task.Artifact(),
			Error:    describe(task.Err()),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// usageEntry is one row of the token accounting.
type usageEntry struct {
	Provider         string  `json:"provider"`
	Model            string  `json:"model"`
	Requests         int     `json:"requests"`
	PromptTokens     int     `json:"promptTokens"`
	CompletionTokens int     `json:"completionTokens"`
	Cost             float64 `json:"cost"`
	CostKnown        bool    `json:"costKnown"`
}

// handleUsage reports the token accounting of the run; a run without a tracker
// simply reports no entries.
func (s *Server) handleUsage(w http.ResponseWriter, _ *http.Request) {
	entries := []usageEntry{}
	for _, e := range s.usage.Snapshot() {
		entries = append(entries, usageEntry{
			Provider:         e.Provider,
			Model:            e.Model,
			Requests:         e.Requests,
			PromptTokens:     e.PromptTokens,
			CompletionTokens: e.CompletionTokens,
			Cost:             e.Cost,
			CostKnown:        e.CostKnown,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

// staticFiles gives the content type of the files the front end is made of.
var staticFiles = map[string]string{
	"automation.js":    "text/javascript; charset=utf-8",
	"chat-workflow.js": "text/javascript; charset=utf-8",
	"library.js":       "text/javascript; charset=utf-8",
	"automation.css":   "text/css; charset=utf-8",
	"board.js":         "text/javascript; charset=utf-8",
	"board.css":        "text/css; charset=utf-8",
	"index.html":       "text/html; charset=utf-8",
	"limits.js":        "text/javascript; charset=utf-8",
	"network.js":       "text/javascript; charset=utf-8",
	"repo.js":          "text/javascript; charset=utf-8",
	"repo.css":         "text/css; charset=utf-8",
	"app.js":           "text/javascript; charset=utf-8",
	"style.css":        "text/css; charset=utf-8",
}

// handleStatic serves the embedded front end. Only known files of the embedded
// file system are answered, and a missing one is a plain 404: the server never
// redirects, so a broken link cannot turn into an unexpected hop.
func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeError(w, http.StatusMethodNotAllowed, "метод не поддерживается")
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		name = "index.html"
	}
	if info, err := fs.Stat(s.assets, name); err != nil || info.IsDir() {
		writeError(w, http.StatusNotFound, "нет такого файла")
		return
	}
	data, err := fs.ReadFile(s.assets, name)
	if err != nil {
		writeError(w, http.StatusNotFound, "нет такого файла")
		return
	}
	contentType, ok := staticFiles[path.Base(name)]
	if !ok {
		if kind := mime.TypeByExtension(path.Ext(name)); kind != "" {
			contentType = kind
		} else {
			contentType = "application/octet-stream"
		}
	}
	w.Header().Set("Content-Type", contentType)
	// The front end changes with every build of a local tool, so the browser
	// must never serve a stale copy of it: an old stylesheet against a new page
	// leaves the interface broken in ways that look like code bugs — a panel
	// without its rules, for one, drops to the bottom of the page as a plain
	// block. The assets are small and served from memory, so nothing is lost by
	// asking for a fresh copy every time.
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(data)
}
