package uiserver

// This file holds the role endpoints: the cards of the top of the page. In
// the chat mode the roles live in a small file the interface edits; in the
// project mode they are mapped from the slots of the specification and are
// read-only. The view carries the live state of every slot — busy, spent — so
// one call feeds the cards.

import (
	"net/http"
	"strings"

	"agentum/internal/agentlog"
	"agentum/internal/core"
	"agentum/internal/mesh"
	"agentum/internal/orchestr"
	"agentum/internal/roles"
)

// roleView is one role as the interface shows it: the stored card plus the
// live state of its slot.
type roleView struct {
	orchestr.Counters
	Limits   *core.RoleLimits `json:"limits,omitempty"`
	Name     string           `json:"name"`
	Model    string           `json:"model"`
	System   string           `json:"system"`
	Tools    []string         `json:"tools"`
	Main     bool             `json:"main"`
	ReadOnly bool             `json:"readOnly,omitempty"`
	Busy     bool             `json:"busy"`
	Running  string           `json:"running,omitempty"`
	Spent    int              `json:"spent"`
	Budget   int              `json:"budget"`
	// Status is the model health probed in the background: "online",
	// "steady", or "offline"; empty until the first probe lands.
	Status string `json:"status,omitempty"`
	// StatusNote explains a non-obvious state, for the card tooltip.
	StatusNote string `json:"statusNote,omitempty"`
	// Reasoning is the reasoning effort the slot asks of its model, empty
	// when the model decides on its own.
	Reasoning      string `json:"reasoning,omitempty"`
	LocalReasoning bool   `json:"localReasoning,omitempty"`
}

// rolesResponse is the payload of /api/roles.
type rolesResponse struct {
	Path     string     `json:"path"`
	ReadOnly bool       `json:"readOnly"`
	Main     string     `json:"main"`
	Roles    []roleView `json:"roles"`
}

// mainRole reports the role the interface talks to: the main slot of the
// project, or the reserved orchestrator role when no slot is marked main, so
// the specification mode keeps working.
func (s *Server) mainRole() string {
	if main := s.project.MainRole(); main != "" {
		return main
	}
	if orch := s.project.Orchestrator(); orch != nil {
		return orch.Role()
	}
	return ""
}

// live fills the live part of one role view from its slot, when the project
// runs one under the same name.
func (s *Server) live(view *roleView) {
	slot, ok := s.project.Slot(view.Name)
	if !ok {
		return
	}
	running := slot.RunningTask()
	view.Busy = running != ""
	view.Running = running
	view.Spent = slot.Spent()
	view.Counters = slot.Counters()
	view.Limits = slot.Limits()
	view.Budget = slot.Budget()
	view.Reasoning = slot.Reasoning()
	// The slot's model is what actually runs. A switch made through the
	// interface lives in the slot and not in the role file, so the slot wins
	// here — otherwise the card would keep showing the value the file was
	// written with and forget the switch on the next refresh.
	view.Model = slot.Model()
	view.LocalReasoning = s.localReasoning(view.Model)
}

func (s *Server) localReasoning(ref string) bool {
	return ref != "" && s.network != nil && s.network.Registry != nil && !strings.HasPrefix(ref, mesh.Prefix) && s.network.LocalReasoning(ref)
}

func (s *Server) handleThinking(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	slot, ok := s.project.Slot(r.URL.Query().Get("role"))
	if !ok || !s.localReasoning(slot.Model()) {
		writeJSON(w, http.StatusOK, core.ThinkingPreview{})
		return
	}
	writeJSON(w, http.StatusOK, slot.ThinkingPreview())
}

// handleGetRoles returns the role cards: the file when the interface may edit
// it, the slots of the specification when it may not.
func (s *Server) handleGetRoles(w http.ResponseWriter, _ *http.Request) {
	out := rolesResponse{Roles: []roleView{}, Main: s.mainRole()}
	if s.roles == "" {
		// Project mode: the specification owns the roles.
		out.ReadOnly = true
		for _, name := range s.project.Roles() {
			slot, ok := s.project.Slot(name)
			if !ok {
				continue
			}
			view := roleView{
				Name:     name,
				Model:    slot.Model(),
				System:   slot.System(),
				Tools:    slot.Tools(),
				Main:     name == s.mainRole(),
				ReadOnly: true,
			}
			s.live(&view)
			out.Roles = append(out.Roles, view)
		}
		s.probeStatuses(&out)
		writeJSON(w, http.StatusOK, out)
		return
	}
	doc, err := roles.Load(s.roles)
	if err != nil {
		writeError(w, http.StatusNotFound, "файл ролей не читается: "+err.Error())
		return
	}
	out.Path = s.roles
	for _, role := range doc.Roles {
		view := roleView{
			Name:   role.Name,
			Model:  role.Model,
			System: role.System,
			Tools:  role.Tools,
			Main:   role.Main,
		}
		s.live(&view)
		out.Roles = append(out.Roles, view)
	}
	s.probeStatuses(&out)
	writeJSON(w, http.StatusOK, out)
}

// probeStatuses fills the model health of every role view from the checker.
// The set of references is refreshed here, so a role added through the
// interface is probed without a restart; a role without a checker simply
// stays without a status.
func (s *Server) probeStatuses(out *rolesResponse) {
	if s.models == nil {
		return
	}
	refs := make([]string, 0, len(out.Roles))
	for _, role := range out.Roles {
		if role.Model != "" {
			refs = append(refs, role.Model)
		}
	}
	if len(refs) == 0 {
		return
	}
	s.models.SetRefs(refs)
	states := s.models.Snapshot(refs)
	for i := range out.Roles {
		if e, ok := states[out.Roles[i].Model]; ok {
			out.Roles[i].Status = e.State.String()
			out.Roles[i].StatusNote = e.Detail
		}
	}
}

// rolesRequest is the body of POST /api/roles: the whole card list. The roles
// are a pointer so a body without the key — a client bug — is told apart from
// a deliberate empty list, which must stay possible: the chat simply waits for
// the first role then.
type rolesRequest struct {
	Roles   *[]roleForm `json:"roles"`
	Restart bool        `json:"restart,omitempty"`
}

// roleForm is one card of the save request.
type roleForm struct {
	Limits    *core.RoleLimits `json:"limits,omitempty"`
	Name      string           `json:"name"`
	Model     string           `json:"model"`
	System    string           `json:"system"`
	Tools     []string         `json:"tools"`
	Main      bool             `json:"main"`
	Reasoning string           `json:"reasoning,omitempty"`
}

// handleSaveRoles saves the role list: the cards are validated, written
// atomically, and recorded in the journal; with restart the run restarts in
// its own contour right after, because the slots are built at the start.
func (s *Server) handleSaveRoles(w http.ResponseWriter, r *http.Request) {
	if s.roles == "" {
		writeError(w, http.StatusConflict, "роли задаёт спецификация проекта: карточки только для чтения")
		return
	}
	var req rolesRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Roles == nil {
		// A body without the roles key is a client mistake, and saving it as an
		// empty list would wipe every card; refuse instead of destroying them.
		writeError(w, http.StatusBadRequest, "в запросе нет списка ролей")
		return
	}
	doc := roles.Doc{}
	for _, form := range *req.Roles {
		doc.Roles = append(doc.Roles, roles.Role{
			Name:      strings.TrimSpace(form.Name),
			Model:     strings.TrimSpace(form.Model),
			System:    strings.TrimSpace(form.System),
			Tools:     form.Tools,
			Main:      form.Main,
			Reasoning: strings.TrimSpace(form.Reasoning),
			Limits:    form.Limits,
		})
	}
	if err := doc.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// A team without a main role cannot take questions: the first card
	// becomes the main one, so a team built card by card always has someone
	// to talk to. The promotion is written with the team, and the running
	// project receives the same team, so file and slots never disagree.
	if len(doc.Roles) > 0 {
		hasMain := false
		for i := range doc.Roles {
			if doc.Roles[i].Main {
				hasMain = true
				break
			}
		}
		if !hasMain {
			doc.Roles[0].Main = true
		}
	}
	if err := roles.Save(s.roles, doc); err != nil {
		writeError(w, http.StatusInternalServerError, "не удалось сохранить: "+err.Error())
		return
	}
	// Every saved role joins the catalog, so a role created or edited here can
	// be added back to the chat later from the "+ Роль" picker.
	s.collectRoles(doc)
	s.journal.Record(confirmSlot, agentlog.KindRolesUpdated, map[string]string{"path": s.roles})
	note := "Чтобы применить сохранённые настройки, перезапустите программу"
	applied := s.applyRolesDoc(&doc)
	if applied {
		note = "роли применены на лету"
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": s.roles, "note": note, "applied": applied})
}

// applyRolesDoc applies a saved role document to the running project, live,
// and reports whether it did. A builder is needed to turn the document into
// slot specifications the project can apply; without one, or when the project
// refuses the team, false is returned and the caller tells the user to restart.
func (s *Server) applyRolesDoc(doc *roles.Doc) bool {
	if s.buildSlots == nil || s.project == nil {
		return false
	}
	specs, err := s.buildSlots(doc)
	if err != nil {
		s.journal.Record(confirmSlot, agentlog.KindRolesUpdated, map[string]string{"path": s.roles, "error": err.Error()})
		return false
	}
	if err := s.project.SetRoles(specs); err != nil {
		s.journal.Record(confirmSlot, agentlog.KindRolesUpdated, map[string]string{"path": s.roles, "error": err.Error()})
		return false
	}
	s.bindChatSlots()
	return true
}
