package uiserver

import (
	"agentum/internal/automation"
	"agentum/internal/chatgptauth"
	"agentum/internal/devloop"
	"agentum/internal/foundation"

	"agentum/internal/network"
	"agentum/internal/notify"
	"agentum/internal/orchestr"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
)

// Start the scheduler when the selected project is opened, even if the
// orchestration window has not been visited in this session.
func (l *LocalFoundation) EnableAutomation(root string, m *network.Manager, p *orchestr.Project, n *notify.Notifier) error {
	l.start = func(db *foundation.Engine) (*automation.Controller, error) {
		return automation.Open(db, root, projectRuntime{m, p, n, &l.mcp})
	}
	_, err := l.get()
	return err
}
func (l *LocalFoundation) automationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/automation/library", l.handleAutomation)
	mux.HandleFunc("POST /api/v1/automation/workspace", l.handleAutomation)
	mux.HandleFunc("POST /api/v1/automation/{id}/preview", l.handleAutomation)
	mux.HandleFunc("POST /api/v1/automation/{id}/save-copy", l.handleAutomation)
	mux.HandleFunc("GET /api/v1/automation/{id}/draft", l.handleAutomation)
	for _, path := range []string{"GET /api/v1/automation", "GET /api/v1/automation/{id}", "GET /api/v1/automation/{id}/archive", "POST /api/v1/automation"} {
		mux.HandleFunc(path, l.handleAutomation)
	}
}
func (l *LocalFoundation) handleAutomation(w http.ResponseWriter, r *http.Request) {
	db, err := l.get()
	if err != nil {
		foundationError(w, err)
		return
	}
	a := l.automation
	if a == nil {
		foundationError(w, foundation.ErrMissing)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var out any
	id := r.PathValue("id")
	switch {
	case r.Pattern == "POST /api/v1/automation/library":
		if r.Header.Get("X-Agentum-Project") != db.ProjectID() {
			foundationError(w, foundation.ErrConflict)
			return
		}
		var input automation.LibraryRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&input) != nil || dec.Decode(&struct{}{}) != io.EOF {
			foundationError(w, foundation.ErrInvalid)
			return
		}
		out, err = a.Library(input)
		if err == foundation.ErrInvalid {
			writeError(w, 400, "Проверьте поля, формат пакета и контрольную сумму. Секреты и приватные пути не допускаются.")
			return
		}
	case r.Pattern == "POST /api/v1/automation/workspace":
		if r.Header.Get("X-Agentum-Project") != db.ProjectID() {
			foundationError(w, foundation.ErrConflict)
			return
		}
		var req struct {
			Action, ID, Goal, Choice, Directory string
			Preview                             bool
			Version                             int64
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		switch req.Action {
		case "route":
			out = a.Route(req.Goal, req.Choice)
		case "environment":
			out = devloop.Inspect()
		case "install-node", "select-node":
			if !a.AllowsLocalDevelopment() {
				foundationError(w, foundation.ErrDenied)
				return
			}
			if e := devloop.ConfigureNode(r.Context(), req.Directory, req.Action == "install-node"); e != nil {
				writeError(w, 400, "Не удалось подготовить Node.js. "+e.Error())
				return
			}
			out = devloop.Inspect()
		case "diff", "undo":
			out, err = a.Patch(req.ID, req.Version, req.Action == "undo")
		case "stop-screen":
			a.StopDesktop(req.ID)
			out = true
		case "screen":
			tool := l.mcp.desktop(a.DesktopGrant(req.ID))
			if tool == nil {
				out = screenStatus{Stopped: true, Message: "Доступ завершён"}
			} else {
				out, err = tool.command(req.Choice, req.Version, req.Preview)
			}
		default:
			err = foundation.ErrInvalid
		}
	case r.Pattern == "POST /api/v1/automation/{id}/preview":
		if r.Header.Get("X-Agentum-Project") != db.ProjectID() {
			foundationError(w, foundation.ErrConflict)
			return
		}
		var req struct {
			Version int64
			Stop    bool
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		var url string
		url, err = a.Preview(id, req.Version, req.Stop)
		if os.IsNotExist(err) || os.IsPermission(err) {
			writeError(w, 409, "Не удалось открыть папку проверенной сборки. Проверьте путь и наличие index.html.")
			return
		}
		opened := err == nil && url != "" && chatgptauth.OpenBrowser(url) == nil
		out = map[string]any{"url": url, "opened": opened}
	case r.Pattern == "POST /api/v1/automation/{id}/save-copy":
		if r.Header.Get("X-Agentum-Project") != db.ProjectID() {
			foundationError(w, foundation.ErrConflict)
			return
		}
		var req struct{ Version int64 }
		if !decodeJSON(w, r, &req) {
			return
		}
		var path string
		path, err = a.SaveCopy(id, req.Version)
		if _, ok := err.(*os.PathError); ok {
			writeError(w, 409, "Не удалось создать копию. Проверьте права на папку и свободное место или скачайте ZIP.")
			return
		}
		out = map[string]string{"path": path}
	case r.Method == "POST":
		if r.Header.Get("X-Agentum-Project") != db.ProjectID() {
			foundationError(w, foundation.ErrConflict)
			return
		}
		var cmd automation.Request
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyWithAttachments))
		decoder.DisallowUnknownFields()
		var input struct {
			automation.Request
			Access      roleAccess
			Attachments []Attachment
		}
		if decoder.Decode(&input) != nil || decoder.Decode(&struct{}{}) != io.EOF {
			foundationError(w, foundation.ErrInvalid)
			return
		}
		cmd = input.Request
		grantDesktop := cmd.Action == "allow_desktop"
		if grantDesktop && (!input.Access.Desktop || input.Access.Screen == nil || input.Access.Web || input.Access.SSH != nil || input.Access.Image != "" || len(cmd.Spec.ChatRoles) != 1) {
			foundationError(w, foundation.ErrDenied)
			return
		}
		if cmd.Spec.Desktop || cmd.Spec.DesktopRole != "" || input.Access.Screen != nil && !input.Access.Desktop || ((input.Access.Desktop || input.Access.Web) && (cmd.Action != "start" && !grantDesktop || cmd.Spec.Mode == automation.Operator)) {
			foundationError(w, foundation.ErrDenied)
			return
		}
		cmd.Spec.Desktop = input.Access.Desktop
		if cmd.Spec.Desktop {
			settings := input.Access.Screen
			if settings == nil {
				settings = &screenOptions{Mode: "auto"}
				input.Access.Screen = settings
			}
			if settings.Role == "" && len(cmd.Spec.ChatRoles) > 0 {
				settings.Role = cmd.Spec.ChatRoles[0]
			}
			idx := slices.Index(cmd.Spec.ChatRoles, settings.Role)
			if idx < 0 || !slices.Contains([]string{"auto", "vision", "helper", "uia"}, settings.Mode) || settings.Mode == "helper" && (settings.Helper == "" || settings.Binding == "") {
				writeError(w, 400, "Проверьте роль управления ПК и режим зрения.")
				return
			}
			cmd.Spec.DesktopRole = fmt.Sprintf("chat-%d", idx)
		}
		reconnect := cmd.Action == "resume" || cmd.Action == "develop"
		if len(cmd.Spec.MCP) > 0 && ((!reconnect && (cmd.Action != "start" || len(cmd.Spec.ChatRoles) == 0)) || !l.mcp.valid(cmd.Spec.MCP)) {
			writeError(w, 409, "Подключите инструменты MCP заново через «+ Роль».")
			return
		}
		if reconnect && !cmd.Blender && len(cmd.Spec.MCP) == 0 {
			if prev, e := a.Get(cmd.ID); e == nil && len(prev.Spec.MCP) > 0 && (prev.Development == nil || !prev.Development.Blender) && !l.mcp.valid(prev.Spec.MCP) {
				writeError(w, 409, "Подключите MCP через «+ Роль» и подтвердите прежний набор инструментов либо выберите фоновый Blender.")
				return
			}
		}
		if len(input.Attachments) > 0 {
			if cmd.Action != "start" || len(cmd.Spec.ChatRoles) == 0 || len(cmd.Spec.Images) > 0 || cmd.Spec.AttachmentText != "" {
				foundationError(w, foundation.ErrInvalid)
				return
			}
			files, err := prepareAttachments(input.Attachments)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			if len(files.warnings) > 0 {
				writeError(w, http.StatusBadRequest, files.warnings[0].Message)
				return
			}
			cmd.Spec.AttachmentText = files.prompt
			cmd.Spec.Images = files.imageURLs()
			if cmd.Spec.Goal == "" {
				cmd.Spec.Goal = "Изучи вложения и выполни задание из сообщения."
			}
		}
		if cmd.Spec.RoleGrant != "" || cmd.Spec.ImageRun != "" {
			foundationError(w, foundation.ErrInvalid)
			return
		}
		extras, accessErr := input.Access.tools()
		if accessErr != nil {
			writeError(w, 400, accessErr.Error())
			return
		}
		cmd.Key = r.Header.Get("Idempotency-Key")
		var existingGrant bool
		if len(extras) > 0 {
			if (cmd.Action != "start" && !grantDesktop) || len(cmd.Spec.ChatRoles) == 0 {
				foundationError(w, foundation.ErrInvalid)
				return
			}
			cmd.Spec.RoleGrant = l.mcp.roleID(cmd.Key, input.Access)
			cmd.Spec.ImageRun = input.Access.Image
			_, existingGrant = l.mcp.roles.LoadOrStore(cmd.Spec.RoleGrant, extras)
		}
		id, err = a.Command(r.Context(), cmd)
		if err != nil && cmd.Spec.RoleGrant != "" && !existingGrant {
			l.mcp.roles.Delete(cmd.Spec.RoleGrant)
		}
		out = map[string]string{"id": id}
	case id == "":
		out, err = a.View(r.Context(), r.URL.Query().Get("catalog") == "1")
	case r.Pattern == "GET /api/v1/automation/{id}/archive" || r.Pattern == "GET /api/v1/automation/{id}/draft":
		var data []byte
		name := "Agentum-" + id + ".zip"
		if r.Pattern == "GET /api/v1/automation/{id}/draft" {
			version, _ := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
			data, err = a.Draft(id, version)
			name = "Agentum-draft-" + id + ".zip"
		} else {
			data, err = a.Archive(id)
		}
		if err == nil {
			w.Header().Set("Content-Type", "application/zip")
			w.Header().Set("Content-Disposition", "attachment; filename="+name)
			_, _ = w.Write(data)
			return
		}
	default:
		var job automation.Job
		if r.URL.Query().Get("chat") == "1" {
			job, err = a.ChatView(id)
			for i := range job.Live {
				// Send a bounded tail of visible output, never tool arguments.
				tail := []rune(job.Live[i].Text)
				job.Live[i].Text = string(tail[max(0, len(tail)-8192):])
			}
			job.Resources = nil
			job.Sources = nil
			job.VerifiedBase = nil
			job.Spec.Images = nil
			job.Spec.AttachmentText = ""
			job.History = nil
			job.Knowledge = nil
			for i := range job.Tasks {
				if job.Spec.Hybrid {
					t := &job.Tasks[i]
					for _, f := range t.Changes {
						if !slices.Contains(t.Files, f.Path) {
							t.Files = append(t.Files, f.Path)
						}
					}
				}
				job.Tasks[i].Changes = nil
				job.Tasks[i].Result = clip(job.Tasks[i].Result, 700)
			}
		} else {
			job, err = a.Get(id)
		}
		out = job
	}
	if err != nil {
		foundationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
