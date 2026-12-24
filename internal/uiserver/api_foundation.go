package uiserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"agentum/internal/automation"
	"agentum/internal/core"
	"agentum/internal/foundation"
	"agentum/internal/network"
	"agentum/internal/policy"
)

// One coordinator per selected workspace, opened on demand. A failure to
// open this optional database must not disable the existing chat.
type LocalFoundation struct {
	mcp        teamMCP
	operator   operatorBridge
	mu         sync.Mutex
	open       func() (*foundation.Engine, error)
	engine     *foundation.Engine
	automation *automation.Controller
	start      func(*foundation.Engine) (*automation.Controller, error)
	closed     bool
}

func NewLocalFoundation(workspace, contour string, registry *network.Manager, permissions *policy.Effective) *LocalFoundation {
	return &LocalFoundation{open: func() (*foundation.Engine, error) {
		dir, err := os.UserConfigDir()
		if err != nil {
			return nil, err
		}
		return foundation.Open(filepath.Join(dir, "Agentum", "projects"), workspace, contour, localGenerator{registry, permissions})
	}}
}
func (l *LocalFoundation) get() (*foundation.Engine, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil, foundation.ErrBusy
	}
	if l.engine == nil {
		e, err := l.open()
		if err != nil {
			return nil, err
		}
		l.engine = e
		if l.start != nil {
			l.automation, err = l.start(e)
			if err != nil {
				l.engine = nil
				_ = e.Close()
				return nil, err
			}
		}
	}
	return l.engine, nil
}
func (l *LocalFoundation) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if l.automation != nil {
		l.automation.Close()
	}
	l.mcp.close()
	if l.engine != nil {
		return l.engine.Close()
	}
	return nil
}

type localGenerator struct {
	manager *network.Manager
	policy  *policy.Effective
}

func (g localGenerator) Models() []string {
	var models []string
	if g.manager == nil {
		return models
	}
	for _, ref := range g.manager.LocalModels() {
		info, err := g.manager.ProviderFor(ref)
		if err == nil && g.policy.AllowsProvider(info) {
			models = append(models, ref)
		}
	}
	return models
}
func (g localGenerator) Generate(ctx context.Context, ref, instructions, input string) (string, error) {
	// Recheck the local-only project policy and disable the registry fallback.
	allowed := false
	for _, id := range g.Models() {
		if id == ref {
			allowed = true
			break
		}
	}
	if !allowed {
		return "", foundation.ErrDenied
	}
	ctx = policy.WithFallbackCheck(ctx, func(policy.ProviderInfo) error { return foundation.ErrDenied })
	var out strings.Builder
	err := g.manager.ChatStreamUsage(ctx, ref, []core.Message{{Role: "system", Content: instructions}, {Role: "user", Content: input}}, nil, func(ev core.StreamEvent) error {
		switch ev.Kind {
		case core.EventToolCall:
			return foundation.ErrDenied
		case core.EventText:
			if out.Len()+len(ev.Text) > 16384 {
				return foundation.ErrInvalid
			}
			out.WriteString(ev.Text)
		}
		return nil
	}, nil)
	return out.String(), err
}

func foundationError(w http.ResponseWriter, err error) {
	status, code, message := 503, "storage_unavailable", "Хранилище проекта недоступно"
	switch {
	case errors.Is(err, foundation.ErrDenied):
		status, code, message = 403, "permission_denied", "Для этой операции нет разрешения"
	case errors.Is(err, foundation.ErrInvalid):
		status, code, message = 422, "invalid_input", "Проверьте формат, размер и обязательные поля"
	case errors.Is(err, foundation.ErrConflict):
		status, code, message = 409, "conflict", "Состояние изменилось. Обновите список"
	case errors.Is(err, foundation.ErrMissing):
		status, code, message = 404, "not_found", "Запуск не найден"
	case errors.Is(err, foundation.ErrBusy):
		status, code, message = 409, "busy", "Координатор занят. Проверьте другие окна проекта или дождитесь завершения задачи"
	case errors.Is(err, foundation.ErrSource):
		status, code, message = 409, "source_changed", "Проверьте файл и точную цитату. Если файл изменился, создайте новый черновик"
	case errors.Is(err, automation.ErrUnavailable):
		status, code, message = 409, "unavailable", "Исполнитель недоступен. Проверьте узел и выбранную модель"
	}
	var issue *automation.AgentError
	if errors.As(err, &issue) {
		message = issue.Error()
	}
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

func (l *LocalFoundation) routes(mux *http.ServeMux) {
	l.automationRoutes(mux)
	mux.HandleFunc("GET /api/v1/events/stream", l.stream)
	for _, path := range []string{"GET /api/v1/runs", "GET /api/v1/runs/{id}", "GET /api/v1/board", "GET /api/v1/events", "POST /api/v1/runs", "POST /api/v1/runs/{id}/decision", "POST /api/v1/runs/{id}/retry", "POST /api/v1/runs/{id}/cancel"} {
		mux.HandleFunc(path, l.handle)
	}
}

func (l *LocalFoundation) stream(w http.ResponseWriter, r *http.Request) {
	e, err := l.get()
	if err != nil {
		foundationError(w, err)
		return
	}
	if r.URL.Query().Get("project") != e.ProjectID() {
		foundationError(w, foundation.ErrConflict)
		return
	}
	id := r.Header.Get("Last-Event-ID")
	if id == "" {
		id = r.URL.Query().Get("after")
	}
	if id == "" {
		id = "0"
	}
	cursor, err := strconv.ParseInt(id, 10, 64)
	if err != nil || cursor < 0 {
		foundationError(w, foundation.ErrInvalid)
		return
	}
	sw, ok := newSSEWriter(w)
	if !ok {
		return
	}
	ping := time.NewTicker(eventPing)
	defer ping.Stop()
	for r.Context().Err() == nil {
		events, changed, err := e.Watch(cursor)
		if err != nil {
			return
		}
		for _, event := range events {
			data, err := json.Marshal(event)
			if err != nil {
				return
			}
			if _, err = fmt.Fprintf(w, "id: %d\nevent: change\ndata: %s\n\n", event.Sequence, data); err != nil {
				return
			}
			sw.flush.Flush()
			cursor = event.Sequence
		}
		if len(events) > 0 {
			continue
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		case <-ping.C:
			if sw.ping() != nil {
				return
			}
		}
	}
}
func (l *LocalFoundation) handle(w http.ResponseWriter, r *http.Request) {
	e, err := l.get()
	if err != nil {
		foundationError(w, err)
		return
	}
	var out any
	status := 200
	if r.Method == http.MethodPost {
		var run foundation.Run
		run, err = l.command(w, r, e)
		out = run
		if run.State == foundation.Running {
			status = 202
		}
	} else {
		after := int64(0)
		if q := r.URL.Query().Get("after"); q != "" {
			after, err = strconv.ParseInt(q, 10, 64)
			if err != nil || after < 0 {
				foundationError(w, foundation.ErrInvalid)
				return
			}
		}
		switch r.URL.Path {
		case "/api/v1/board":
			out, err = e.Board(after)
		case "/api/v1/events":
			out, err = e.Events(after)
		case "/api/v1/runs":
			out, err = e.Overview()
		default:
			out, err = e.Run(r.PathValue("id"))
		}
	}
	if err != nil {
		foundationError(w, err)
		return
	}
	writeJSON(w, status, out)
}
func (l *LocalFoundation) command(w http.ResponseWriter, r *http.Request, e *foundation.Engine) (foundation.Run, error) {
	var zero foundation.Run
	if r.Header.Get("X-Agentum-Project") != e.ProjectID() {
		return zero, foundation.ErrConflict
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<10))
	if err != nil {
		return zero, foundation.ErrInvalid
	}
	c := foundation.Command{Key: r.Header.Get("Idempotency-Key"), RunID: r.PathValue("id")}
	if c.RunID == "" {
		c.Action = foundation.Start
		if err = foundation.DecodeStrict(data, &c.Input); err != nil {
			return zero, err
		}
	} else {
		c.Revision, err = strconv.ParseInt(strings.Trim(r.Header.Get("If-Match"), `"`), 10, 64)
		if err != nil || c.Revision < 1 {
			return zero, foundation.ErrInvalid
		}
		switch filepath.Base(r.URL.Path) {
		case "decision":
			var d struct {
				Action foundation.Action `json:"decision"`
				Digest string            `json:"input_digest"`
			}
			if foundation.DecodeStrict(data, &d) != nil || (d.Action != foundation.Approve && d.Action != foundation.Reject) || d.Digest == "" {
				return zero, foundation.ErrInvalid
			}
			c.Action, c.Digest = d.Action, d.Digest
		case "retry", "cancel":
			if len(data) != 0 && foundation.DecodeStrict(data, &struct{}{}) != nil {
				return zero, foundation.ErrInvalid
			}
			c.Action = foundation.Action(filepath.Base(r.URL.Path))
		default:
			return zero, foundation.ErrInvalid
		}
	}
	return e.Do(c)
}
