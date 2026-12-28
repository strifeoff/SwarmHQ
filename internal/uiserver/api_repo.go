package uiserver

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"agentum/internal/projects"
	"agentum/internal/repo"
)

// Only the desktop session can access this route. Never accept a repository
// working directory from the request or pass through arbitrary git commands.
func (s *Server) handleRepo(w http.ResponseWriter, r *http.Request) {
	var q repo.Request
	if r.Method == http.MethodPost && !decodeJSON(w, r, &q) {
		return
	}
	s.repoMu.Lock()
	defer s.repoMu.Unlock()
	timeout := 20 * time.Second
	if r.Method == http.MethodPost {
		timeout = 3 * time.Minute
	}
	if q.Action == "login" {
		timeout = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	read := r.Method != http.MethodPost || q.Action == "diff" || q.Action == "github" || q.Action == "login"
	if !read {
		if s.projects == "" {
			writeError(w, 409, "В режиме спецификации доступен только просмотр Git")
			return
		}
		for _, role := range s.project.Roles() {
			if slot, ok := s.project.Slot(role); ok && slot.RunningTask() != "" {
				writeError(w, 409, "Дождитесь завершения работы ролей")
				return
			}
		}
	}
	if q.Action == "diff" {
		diff, err := repo.Preview(ctx, s.workspace, q)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]string{"diff": diff})
		return
	}
	current, err := repo.Status(ctx, s.workspace)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, 200, current)
		return
	}
	if !read && q.Action != "clone" && (q.Version != current.Version || s.workspace == "") {
		writeError(w, 409, "Выберите проект и обновите список изменений")
		return
	}
	var result any = map[string]bool{"ok": true}
	switch q.Action {
	case "github", "login", "draft", "private":
		result, err = repo.GitHub(ctx, s.workspace, current, q)
	case "worktree", "clone":
		var parent, path string
		if q.Parent != "" {
			if !filepath.IsAbs(q.Parent) {
				writeError(w, 400, "Нужен полный путь к родительской папке")
				return
			}
			parent, err = normalizeProjectPath(q.Parent)
		} else if s.pickFunc != nil {
			parent, err = s.pickFunc()
		} else {
			writeError(w, 409, "Введите родительскую папку вручную")
			return
		}
		if err == nil && parent == "" {
			writeJSON(w, 200, map[string]bool{"cancelled": true})
			return
		}
		if err == nil {
			path, err = repo.Copy(ctx, s.workspace, parent, current, q)
		}
		if err == nil {
			doc, e := projects.Load(s.projects, s.workspace)
			if e == nil {
				doc.Add(path)
				e = projects.Save(s.projects, doc)
			}
			if e != nil {
				err = errors.New("Копия создана в " + path + ". Добавьте папку в проекты вручную")
			}
			result = map[string]string{"path": path}
		}
	default:
		if q.Action == "init" {
			project, _ := os.Stat(s.workspace)
			installation, _ := os.Stat(filepath.Dir(s.settings))
			if project != nil && installation != nil && os.SameFile(project, installation) {
				writeError(w, 409, "Откройте отдельную папку проекта. Здесь находятся настройки Agentum")
				return
			}
		}
		err = repo.Apply(ctx, s.workspace, current, q)
	}
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, result)
}
