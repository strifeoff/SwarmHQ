package uiserver

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"

	"agentum/internal/automation"
	"github.com/google/uuid"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// A link has a private capability, a fixed team, and a private list of runs.
// Neither the UI token nor project settings are available through this handler.
type operatorBridge struct {
	mu      sync.Mutex
	token   string
	handler http.Handler
	jobs    []string
	roles   []string
}

func (b *operatorBridge) serve(w http.ResponseWriter, r *http.Request) {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	b.mu.Lock()
	key, h := b.token, b.handler
	b.mu.Unlock()
	if h == nil || key == "" || !net.ParseIP(host).IsLoopback() || subtle.ConstantTimeCompare([]byte("Bearer "+key), []byte(r.Header.Get("Authorization"))) != 1 {
		writeError(w, 401, "Нет доступа к Оператору")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	h.ServeHTTP(w, r)
}
func (s *Server) operatorLink(w http.ResponseWriter, r *http.Request) {
	l := s.foundation
	db, err := l.get()
	if err != nil || l.automation == nil {
		writeError(w, 409, "Выберите рабочую папку")
		return
	}
	var input struct {
		Action, Project string
		Roles           []string
		Targets         map[string]string
		External        bool
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	b := &l.operator
	b.mu.Lock()
	defer b.mu.Unlock()
	switch input.Action {
	case "status":
		writeJSON(w, 200, map[string]any{"enabled": b.handler != nil, "roles": b.roles, "jobs": b.jobs, "project": db.ProjectID()})
		return
	case "off":
		b.token = ""
		b.handler = nil
		b.jobs = nil
		b.roles = nil
		writeJSON(w, 200, map[string]bool{"enabled": false})
		return
	case "on":
	default:
		writeError(w, 400, "Неизвестное действие")
		return
	}
	if input.Project != db.ProjectID() || len(input.Roles) < 1 || len(input.Roles) > 12 || len(input.Targets) != len(input.Roles) {
		writeError(w, 409, "Проверьте проект и команду")
		return
	}
	view, err := l.automation.View(r.Context(), true)
	if err != nil {
		writeError(w, 409, "Команда недоступна")
		return
	}
	for _, name := range input.Roles {
		idx := slices.IndexFunc(view.Catalog.Roles, func(a automation.Agent) bool { return a.Name == name })
		if idx < 0 || !slices.ContainsFunc(view.Catalog.Models, func(p automation.Placement) bool {
			return p.Ref == view.Catalog.Roles[idx].Model && p.Binding == input.Targets[name] && (input.External || p.Class == "local")
		}) {
			writeError(w, 409, "Проверьте модели и разрешение на передачу данных")
			return
		}
	}
	key, err := newToken()
	if err != nil {
		writeError(w, 500, "Ключ не создан")
		return
	}
	spec := automation.Spec{Mode: automation.Operator, ChatRoles: input.Roles, External: input.External, Strategy: "automatic", Parallel: max(1, min(4, len(input.Roles)-1)), Trigger: "once"}
	b.jobs = nil
	b.roles = input.Roles
	b.token = key
	b.handler = b.newHandler(key, l.automation, spec, input.Targets)
	writeJSON(w, 200, map[string]string{"token": key, "url": "http://" + r.Host + "/mcp"})
}

func (b *operatorBridge) newHandler(key string, c *automation.Controller, spec automation.Spec, targets map[string]string) http.Handler {
	srv := server.NewMCPServer("Agentum Operator", "1.0", server.WithToolCapabilities(false))
	run := func(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		fail := func(msg string) (*mcp.CallToolResult, error) { return mcp.NewToolResultError(msg), nil }
		if b.token != key {
			return fail("Подключение отключено")
		}
		id := r.GetString("id", "")
		var err error
		if r.Params.Name == "operator_submit" {
			task := spec
			task.Goal = strings.TrimSpace(r.GetString("task", ""))
			if task.Goal == "" || len(task.Goal) > 16384 {
				return fail("Задайте текст задачи до 16 КиБ")
			}
			// One running task per connection, so a chat flood cannot fill the queue.
			if len(b.jobs) > 0 {
				prev, e := c.Get(b.jobs[len(b.jobs)-1])
				if e == nil && (prev.State == "running" || prev.State == "waiting_input") {
					return fail("Оператор занят. Ответьте на уточнение, дождитесь результата или отмените задачу.")
				}
			}
			id, err = c.Command(ctx, automation.Request{Action: "start", Key: uuid.NewString(), Spec: task, Targets: targets})
			if err != nil {
				return fail("Команда недоступна. Проверьте проект и подключение в Agentum.")
			}
			b.jobs = append(b.jobs, id)
		} else if !slices.Contains(b.jobs, id) {
			return fail("Задача недоступна")
		}
		j, err := c.Get(id)
		if err != nil || j.Spec.Mode != automation.Operator {
			return fail("Задача недоступна")
		}
		if r.Params.Name == "operator_answer" || r.Params.Name == "operator_cancel" {
			action := strings.TrimPrefix(r.Params.Name, "operator_")
			_, err = c.Command(ctx, automation.Request{Action: action, ID: id, Key: uuid.NewString(), Value: r.GetString("answer", ""), Version: j.Version})
			if err != nil {
				return fail("Проверьте ответ и текущий статус задачи")
			}
			j, err = c.Get(id)
			if err != nil {
				return fail("Задача недоступна")
			}
		}
		out, _ := json.Marshal(map[string]any{"id": id, "state": j.State, "question": j.Question, "options": j.Options, "report": j.Report, "reason": j.Reason})
		return mcp.NewToolResultText(string(out)), nil
	}
	id := mcp.WithString("id", mcp.Required(), mcp.Description("ID задачи этого подключения"))
	srv.AddTool(mcp.NewTool("operator_submit", mcp.WithDescription("Передать задачу команде Оператора"), mcp.WithString("task", mcp.Required())), run)
	srv.AddTool(mcp.NewTool("operator_status", mcp.WithDescription("Получить состояние, вопрос или отчёт"), id), run)
	srv.AddTool(mcp.NewTool("operator_answer", mcp.WithDescription("Ответить на уточнение"), id, mcp.WithString("answer", mcp.Required())), run)
	srv.AddTool(mcp.NewTool("operator_cancel", mcp.WithDescription("Остановить задачу"), id), run)
	return server.NewStreamableHTTPServer(srv, server.WithStateLess(true), server.WithDisableStreaming(true), server.WithEndpointPath("/mcp"))
}
