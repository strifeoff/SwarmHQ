package uiserver

// This file holds the endpoints that drive the project: the streamed question,
// the background tasks, the cancellations, and the answers to the run_command
// questions. The event feed lives in events.go.

import (
	"net/http"
	"strings"

	"agentum/internal/core"
	"agentum/internal/orchestr"
)

// chatRequest is the body of /api/chat. Attachments carries the files of the
// question as data URLs; without them the body is exactly the prompt.
type chatRequest struct {
	Access      roleAccess
	MCP         map[string]string
	Slot        string       `json:"slot"`
	Prompt      string       `json:"prompt"`
	Attachments []Attachment `json:"attachments,omitempty"`
}

// handleChat asks one slot and streams its answer as Server-Sent Events: a
// ready frame, then the deltas and the tool calls of the answer, and a closing
// done or error frame. A slot carries one question at a time, so a second
// question to a busy slot is refused instead of interleaving the streams.
func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	var req chatRequest
	// This is the one endpoint whose body may carry file attachments, so it
	// reads under the relaxed limit; every other endpoint keeps maxBody.
	if !decodeJSONWithLimit(w, r, &req, maxBodyWithAttachments) {
		return
	}
	req.Slot = strings.TrimSpace(req.Slot)
	req.Prompt = strings.TrimSpace(req.Prompt)
	switch {
	case req.Prompt == "" && len(req.Attachments) == 0:
		writeError(w, http.StatusBadRequest, "пустой вопрос")
		return
	case len(req.Prompt) > maxPrompt:
		writeError(w, http.StatusBadRequest, "вопрос слишком длинный")
		return
	}
	if req.Slot == "" {
		// The interface talks to the main role: it sees the questions of the
		// user and delegates the work to the other roles itself.
		req.Slot = s.mainRole()
		if req.Slot == "" {
			writeError(w, http.StatusBadRequest, "в проекте нет главной роли: отметьте её карточкой")
			return
		}
	}
	if _, ok := s.project.Slot(req.Slot); !ok {
		writeError(w, http.StatusBadRequest, "нет такого слота: "+req.Slot)
		return
	}
	allowed, release := s.claimSlot(req.Slot)
	if !allowed {
		writeError(w, http.StatusConflict, "слот занят другим вопросом")
		return
	}
	defer release()

	sw, ok := newSSEWriter(w)
	if !ok {
		return
	}
	// The stream is installed before the task is queued: the slot may start
	// answering the moment it picks the task up.
	s.setWriter(req.Slot, sw)
	defer s.setWriter(req.Slot, nil)

	// The attachments are validated before the stream starts: a hard failure
	// (too many files, an oversized total) is an error frame, a refused file
	// is a warning the question runs past.
	prepared, err := prepareQuestion(req.Prompt, req.Attachments)
	if err != nil {
		_ = sw.send("error", map[string]string{"message": err.Error()})
		return
	}
	for _, warning := range prepared.warnings {
		_ = sw.send("warn", map[string]string{"name": warning.Name, "message": warning.Message})
	}
	var task *orchestr.Task
	if req.Access.Desktop || req.Access.Web {
		_ = sw.send("error", map[string]string{"message": "Выберите режим разработчика"})
		return
	}
	extras, roleErr := req.Access.tools()
	if roleErr != nil || len(extras) > 0 && !s.project.Policy().AllowsInternetTool() {
		msg := "Сетевые инструменты отключены политикой проекта"
		if roleErr != nil {
			msg = roleErr.Error()
		}
		_ = sw.send("error", map[string]string{"message": msg})
		return
	}
	tools := core.NewToolRegistry()
	if len(req.MCP) > 0 {
		if s.foundation == nil || !s.project.Policy().AllowsInternetTool() {
			_ = sw.send("error", map[string]string{"message": "MCP недоступен в этом проекте"})
			return
		}
		var e error
		tools, e = s.foundation.mcp.selected(req.MCP)
		if e != nil {
			_ = sw.send("error", map[string]string{"message": "Выберите инструменты MCP заново"})
			return
		}
	}
	if err = registerRoleTools(tools, extras); err != nil {
		_ = sw.send("error", map[string]string{"message": "Конфликт имён инструментов"})
		return
	}
	if tools.Len() > 0 {
		task, err = s.project.SpawnWithMCP(req.Slot, prepared.prompt, SourceChat, prepared.imageURLs(), tools)
	} else {
		task, err = s.project.SpawnWithImages(req.Slot, prepared.prompt, SourceChat, prepared.imageURLs())
	}
	if err != nil {
		_ = sw.send("error", map[string]string{"message": "не удалось создать задачу: " + err.Error()})
		return
	}
	if err := sw.send("ready", map[string]string{"task": task.ID, "slot": task.Role}); err != nil {
		return
	}
	select {
	case <-task.Done():
	case <-r.Context().Done():
		// The interface went away: stop the work instead of leaving it running.
		s.project.Cancel(task.ID)
		<-task.Done()
	}
	switch task.State() {
	case orchestr.StateDone:
		_ = sw.send("done", map[string]string{"task": task.ID, "result": task.Result()})
	case orchestr.StateCancelled:
		_ = sw.send("done", map[string]string{"task": task.ID, "cancelled": "задача отменена"})
	default:
		_ = sw.send("error", map[string]string{"task": task.ID, "message": describe(task.Err())})
	}
}

// spawnRequest is the body of /api/spawn.
type spawnRequest struct {
	Role   string `json:"role"`
	Prompt string `json:"prompt"`
}

// handleSpawn starts a background task in a slot and returns its identifier.
func (s *Server) handleSpawn(w http.ResponseWriter, r *http.Request) {
	var req spawnRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Role = strings.TrimSpace(req.Role)
	req.Prompt = strings.TrimSpace(req.Prompt)
	switch {
	case req.Role == "":
		writeError(w, http.StatusBadRequest, "не указана роль слота")
		return
	case req.Prompt == "":
		writeError(w, http.StatusBadRequest, "пустой запрос")
		return
	case len(req.Prompt) > maxPrompt:
		writeError(w, http.StatusBadRequest, "запрос слишком длинный")
		return
	}
	if _, ok := s.project.Slot(req.Role); !ok {
		writeError(w, http.StatusBadRequest, "нет такого слота: "+req.Role)
		return
	}
	task, err := s.project.Spawn(req.Role, req.Prompt, SourceTask)
	if err != nil {
		writeError(w, http.StatusConflict, "не удалось создать задачу: "+err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"id": task.ID, "role": task.Role, "state": task.State()})
}

// cancelRequest is the body of /api/cancel. An empty identifier or "all"
// cancels every task of the project.
type cancelRequest struct {
	ID string `json:"id"`
}

// handleCancel cancels one task, or every task when no identifier is given.
func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
	var req cancelRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	id := strings.TrimSpace(req.ID)
	if id == "" || strings.EqualFold(id, "all") {
		s.project.CancelAll()
		writeJSON(w, http.StatusOK, map[string]string{"cancelled": "all"})
		return
	}
	if err := s.project.Cancel(id); err != nil {
		writeError(w, http.StatusNotFound, "нет такой задачи: "+id)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"cancelled": id})
}

// confirmRequest is the body of /api/confirm: the identifier of the question
// and the answer of the user.
type confirmRequest struct {
	ID       string `json:"id"`
	Approved bool   `json:"approved"`
}

// handleConfirm answers one pending run_command question.
func (s *Server) handleConfirm(w http.ResponseWriter, r *http.Request) {
	var req confirmRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.ID = strings.TrimSpace(req.ID)
	if req.ID == "" {
		writeError(w, http.StatusBadRequest, "не указан идентификатор подтверждения")
		return
	}
	if s.confirm == nil {
		writeError(w, http.StatusConflict, "подтверждение команд отключено")
		return
	}
	if !s.confirm.Resolve(req.ID, req.Approved) {
		writeError(w, http.StatusNotFound, "вопрос уже закрыт или не найден: "+req.ID)
		return
	}
	state := "denied"
	if req.Approved {
		state = "approved"
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": req.ID, "state": state})
}

// handleApprove reports the state of the auto-approval switch.
func (s *Server) handleApprove(w http.ResponseWriter, _ *http.Request) {
	if s.approveGate == nil {
		writeJSON(w, http.StatusOK, map[string]any{"auto": false, "available": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"auto": s.approveGate.Auto(), "available": true})
}

// approveRequest is the body of POST /api/approve.
type approveRequest struct {
	Auto bool `json:"auto"`
}

// handleApproveSet moves the auto-approval switch of this run.
func (s *Server) handleApproveSet(w http.ResponseWriter, r *http.Request) {
	if s.approveGate == nil {
		writeError(w, http.StatusConflict, "автоподтверждение недоступно в этом запуске")
		return
	}
	var req approveRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"auto": s.approveGate.Set(req.Auto)})
}
