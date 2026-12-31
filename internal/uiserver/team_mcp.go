package uiserver

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"

	"agentum/internal/core"
	"agentum/internal/foundation"
	"agentum/internal/mcp"
	"agentum/internal/mesh"
)

// Only a local UI action may start a configured program. Model calls and
// restored jobs cannot start new servers or expand their tool selection.
type teamMCP struct {
	session string
	roles   sync.Map // Local grants disappear with this project session.
	mu      sync.Mutex
	closed  bool
	servers map[string]*teamServer
}

// Preserve idempotency for retries of the same start request. Never reactivate
// a previous process's permissions or persist an SSH login or key filename.
func (h *teamMCP) roleID(key string, access roleAccess) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.session == "" {
		h.session = mesh.ID()
	}
	data, _ := json.Marshal([]any{h.session, key, access})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

type teamServer struct {
	pool            *mcp.Pool
	registry        *core.ToolRegistry
	id, fingerprint string
}
type serverView struct {
	Name, Command, Fingerprint, ID string
	Tools                          []core.ToolSpec
}

func (h *teamMCP) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for _, sv := range h.servers {
		_ = sv.pool.Close()
	}
	h.servers = nil
}
func (h *teamMCP) valid(names map[string]string) bool {
	_, err := h.selected(names)
	return err == nil
}
func (h *teamMCP) selected(names map[string]string) (*core.ToolRegistry, error) {
	if h == nil || len(names) > 32 {
		return nil, foundation.ErrDenied
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	registry := core.NewToolRegistry()
	for name, id := range names {
		found := false
		for _, sv := range h.servers {
			if sv.id != id {
				continue
			}
			t, ok := sv.registry.Get(name)
			if ok && registry.Register(t) == nil {
				found = true
				break
			}
		}
		if !found {
			return nil, foundation.ErrDenied
		}
	}
	return registry, nil
}
func (s *Server) teamTools(w http.ResponseWriter, r *http.Request) {
	if !s.project.Policy().AllowsInternetTool() {
		writeError(w, 403, "Политика проекта запрещает интернет-инструменты, включая MCP")
		return
	}
	raw, err := os.ReadFile(s.settings)
	if err != nil {
		writeError(w, 400, "Не удалось открыть настройки")
		return
	}
	configs, err := mcp.ParseServers(raw)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	var input struct {
		Server, Fingerprint string
		Disconnect          bool
	}
	if r.Method == "POST" && !decodeJSON(w, r, &input) {
		return
	}
	h := &s.foundation.mcp
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		writeError(w, 409, "Проект закрыт")
		return
	}
	if h.servers == nil {
		h.servers = map[string]*teamServer{}
	}
	// A removed or modified configuration cannot keep an earlier tool grant.
	fingerprints := make(map[string]string, len(configs))
	for _, cfg := range configs {
		b, _ := json.Marshal(cfg)
		fingerprints[cfg.Name] = fmt.Sprintf("%x", sha256.Sum256(b))
	}
	for name, sv := range h.servers {
		if fingerprints[name] != sv.fingerprint {
			_ = sv.pool.Close()
			delete(h.servers, name)
		}
	}
	list := []serverView{}
	matched := false
	for _, cfg := range configs {
		fp := fingerprints[cfg.Name]
		sv := h.servers[cfg.Name]
		if r.Method == "POST" && cfg.Name == input.Server && fp == input.Fingerprint {
			matched = true
			if sv != nil && input.Disconnect {
				_ = sv.pool.Close()
				delete(h.servers, cfg.Name)
				sv = nil
			}
			if !input.Disconnect && sv == nil {
				id, err := newToken()
				if err != nil {
					writeError(w, 500, "Не удалось создать подключение")
					return
				}
				sv = &teamServer{id: id, fingerprint: fp, pool: mcp.NewPool([]mcp.ServerConfig{cfg}, mcp.Options{}), registry: core.NewToolRegistry()}
				if err := sv.pool.Tools(r.Context(), sv.registry); err != nil {
					_ = sv.pool.Close()
					writeError(w, 400, "Сервер MCP не ответил. Проверьте command, args и поддержку stdio.")
					return
				}
				h.servers[cfg.Name] = sv
			}
		}
		view := serverView{Name: cfg.Name, Command: cfg.Command, Fingerprint: fp}
		if sv != nil && sv.fingerprint == fp {
			view.ID = sv.id
			view.Tools = sv.registry.Specs()
		}
		list = append(list, view)
	}
	if r.Method == "POST" && !matched {
		writeError(w, 409, "Конфигурация изменилась. Откройте MCP заново.")
		return
	}
	writeJSON(w, 200, list)
}
