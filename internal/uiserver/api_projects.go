package uiserver

// This file holds the project endpoints: the folders the user granted access
// to and the one that is active. The active folder is the workspace the roles'
// file tools operate in; the plain chat is the empty one. Granting a folder
// only adds it to the list, while selecting one restarts the run in that
// folder, because the workspace is fixed at the start. In the project mode the
// specification owns the workspace, so the list is read-only.

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"agentum/internal/agentlog"
	"agentum/internal/projects"
)

// projectView is one granted folder as the interface shows it: the full path
// and the folder name shown on the card.
type projectView struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

// projectsResponse is the payload of GET /api/projects.
type projectsResponse struct {
	Current  string        `json:"current"`
	ReadOnly bool          `json:"readOnly"`
	Projects []projectView `json:"projects"`
}

// handleGetProjects returns the project folders: the active one and the
// granted list. The current folder is the workspace the run works in; the list
// comes from the project file in the chat mode and is empty in the project
// mode, where the specification owns the workspace.
func (s *Server) handleGetProjects(w http.ResponseWriter, _ *http.Request) {
	out := projectsResponse{Current: s.workspace, Projects: []projectView{}}
	if s.projects == "" {
		out.ReadOnly = true
		writeJSON(w, http.StatusOK, out)
		return
	}
	doc, err := projects.Load(s.projects, s.workspace)
	if err != nil {
		writeError(w, http.StatusNotFound, "файл проектов не читается: "+err.Error())
		return
	}
	out.Current = doc.Current
	for _, p := range doc.Projects {
		out.Projects = append(out.Projects, projectView{Path: p, Name: filepath.Base(p)})
	}
	writeJSON(w, http.StatusOK, out)
}

// projectRequest is the body of the project endpoints: the folder path. An
// empty path selects the plain chat.
type projectRequest struct {
	Path string `json:"path"`
}

// normalizeProjectPath turns a typed folder into an absolute clean path and
// checks that it is a directory the run may work in.
func normalizeProjectPath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return "", errors.New("не каталог")
	}
	return abs, nil
}

// handleAddProject grants access to a folder: it is validated, added to the
// list, and saved, but the run keeps working in its current folder until the
// user selects the new one.
func (s *Server) handleAddProject(w http.ResponseWriter, r *http.Request) {
	s.repoMu.Lock()
	defer s.repoMu.Unlock()
	if s.projects == "" {
		writeError(w, http.StatusConflict, "папки задаёт спецификация проекта: список только для чтения")
		return
	}
	var req projectRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	abs, err := normalizeProjectPath(req.Path)
	if err != nil || abs == "" {
		writeError(w, http.StatusBadRequest, "укажите существующий каталог")
		return
	}
	doc, err := projects.Load(s.projects, s.workspace)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "файл проектов: "+err.Error())
		return
	}
	doc.Add(abs)
	if err := projects.Save(s.projects, doc); err != nil {
		writeError(w, http.StatusInternalServerError, "не удалось сохранить: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"current":  doc.Current,
		"projects": projectViews(doc.Projects),
		"note":     "папка добавлена; нажмите на неё, чтобы переключиться",
	})
}

// handleSelectProject makes a folder the active one — or the plain chat when
// the path is empty — and restarts the run in it, because the workspace is
// fixed at the start. The switch is recorded in the journal before the restart.
func (s *Server) handleSelectProject(w http.ResponseWriter, r *http.Request) {
	s.repoMu.Lock()
	defer s.repoMu.Unlock()
	if s.projects == "" {
		writeError(w, http.StatusConflict, "папки задаёт спецификация проекта: переключение недоступно")
		return
	}
	var req projectRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	abs, err := normalizeProjectPath(req.Path)
	if err != nil {
		writeError(w, http.StatusBadRequest, "указанного каталога нет")
		return
	}
	doc, err := projects.Load(s.projects, s.workspace)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "файл проектов: "+err.Error())
		return
	}
	if doc.Current == abs {
		writeJSON(w, http.StatusOK, map[string]string{"note": "эта папка уже активна"})
		return
	}
	doc.SetCurrent(abs)
	if err := projects.Save(s.projects, doc); err != nil {
		writeError(w, http.StatusInternalServerError, "не удалось сохранить: "+err.Error())
		return
	}
	label := abs
	if label == "" {
		label = "чат"
	}
	s.journal.Record(confirmSlot, agentlog.KindProjectSwitch, map[string]string{"project": abs})
	note := "сохранено; перезапустите программу, чтобы применить"
	if s.restart != nil {
		note = "переключение на " + label + "… перезапуск"
		s.restartSoon(s.contour)
	}
	writeJSON(w, http.StatusOK, map[string]string{"note": note})
}

// Forget only the exact saved entry. No access to the folder itself is needed,
// so the user can also remove moved projects and disconnected drives.
func (s *Server) handleRemoveProject(w http.ResponseWriter, r *http.Request) {
	if s.projects == "" {
		writeError(w, 409, "Список проектов доступен только для чтения")
		return
	}
	var req projectRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	s.repoMu.Lock()
	defer s.repoMu.Unlock()
	doc, err := projects.Load(s.projects, s.workspace)
	if err != nil {
		writeError(w, 500, "Не удалось прочитать список проектов")
		return
	}
	i := slices.Index(doc.Projects, req.Path)
	if req.Path == "" || i < 0 {
		writeError(w, 404, "Папка отсутствует в списке проектов")
		return
	}
	active := doc.Current == req.Path
	if active {
		for _, role := range s.project.Roles() {
			if slot, ok := s.project.Slot(role); ok && slot.RunningTask() != "" {
				writeError(w, 409, "Сначала дождитесь завершения работы ролей")
				return
			}
		}
		doc.SetCurrent("")
	}
	doc.Projects = slices.Delete(doc.Projects, i, i+1)
	if err = projects.Save(s.projects, doc); err != nil {
		writeError(w, 500, "Не удалось сохранить список проектов")
		return
	}
	if active {
		s.journal.Record(confirmSlot, agentlog.KindProjectSwitch, map[string]string{"project": ""})
		if s.restart != nil {
			s.restartSoon(s.contour)
		}
	}
	writeJSON(w, 200, map[string]bool{"restart": active && s.restart != nil, "manual": active && s.restart == nil})
}

// handlePickFolder opens the system folder chooser and returns the chosen
// directory. A cancelled chooser is reported as an empty path, so the form
// simply stays as it was; without a chooser the endpoint reports that it is
// unavailable and the manual path field stays.
func (s *Server) handlePickFolder(w http.ResponseWriter, _ *http.Request) {
	if s.pickFunc == nil {
		writeError(w, http.StatusConflict, "системный выбор папки недоступен: введите путь вручную")
		return
	}
	pick, err := s.pickFunc()
	if err != nil {
		writeError(w, http.StatusBadRequest, describe(err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": pick})
}

// projectViews maps the stored paths to the interface cards.
func projectViews(paths []string) []projectView {
	out := make([]projectView, 0, len(paths))
	for _, p := range paths {
		out = append(out, projectView{Path: p, Name: filepath.Base(p)})
	}
	return out
}
