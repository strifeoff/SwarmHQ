package uiserver

// This file holds the role library endpoint: the catalog of every role the
// user has created, which the "+ Роль" picker lists so a role can be added to
// the chat again instead of recreated. The catalog is filled automatically —
// handleSaveRoles upserts the chat roles into it — and seeded once from the
// role file, so the roles that already exist join it on the first pick.

import (
	"net/http"
	"path/filepath"
	"strings"

	"agentum/internal/agentlog"
	"agentum/internal/core"
	"agentum/internal/roles"
	"agentum/internal/rollib"
)

// roleLibraryPath is the catalog file of the run: next to the role file in the
// chat mode, empty in the project mode, which keeps no library. It is derived
// from the role path on every use, so a run that only learns its role path
// later still finds the catalog.
func (s *Server) roleLibraryPath() string {
	if s.roles == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(s.roles), rollib.FileName)
}

// libraryRoleView is one catalog entry as the interface shows it: the stored
// definition without the main flag, which belongs to the chat, not the catalog.
type libraryRoleView struct {
	Limits    *core.RoleLimits `json:"limits,omitempty"`
	Name      string           `json:"name"`
	Model     string           `json:"model"`
	System    string           `json:"system"`
	Tools     []string         `json:"tools"`
	Reasoning string           `json:"reasoning,omitempty"`
}

// roleLibraryResponse is the payload of /api/role-library.
type roleLibraryResponse struct {
	Path  string            `json:"path"`
	Roles []libraryRoleView `json:"roles"`
}

// handleGetRoleLibrary returns the role catalog. The first call seeds it from
// the role file, so the roles that already exist appear in the picker; later
// calls read the catalog as the saves keep it.
func (s *Server) handleGetRoleLibrary(w http.ResponseWriter, _ *http.Request) {
	lib := s.roleLibraryPath()
	if lib == "" {
		writeError(w, http.StatusConflict, "роли задаёт спецификация проекта: библиотека ролей недоступна")
		return
	}
	if err := rollib.Seed(lib, s.roles); err != nil {
		writeError(w, http.StatusInternalServerError, "не удалось наполнить библиотеку: "+err.Error())
		return
	}
	doc, err := rollib.Load(lib)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "библиотека не читается: "+err.Error())
		return
	}
	out := roleLibraryResponse{Path: lib, Roles: []libraryRoleView{}}
	for _, role := range doc.Roles {
		out.Roles = append(out.Roles, libraryRoleView{
			Name:      role.Name,
			Model:     role.Model,
			System:    role.System,
			Tools:     role.Tools,
			Reasoning: role.Reasoning,
			Limits:    role.Limits,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// collectRoles upserts the saved chat roles into the library so every role the
// user creates or edits joins the catalog. It is a no-op in the project mode,
// which keeps no library, and a failure here never fails the save itself: the
// chat roles are already on disk, and the catalog catches up on the next one.
func (s *Server) collectRoles(doc roles.Doc) {
	lib := s.roleLibraryPath()
	if lib == "" {
		return
	}
	_ = rollib.Upsert(lib, doc.Roles)
}

// handleSaveRoleLibrary saves the whole catalog: the settings list the library
// roles with their edits and deletions, the list is validated and written as
// it is. The main flag is dropped — being main is a property of the chat, not
// of a catalog entry — and the catalog never touches the live team: a role in
// the chat keeps its own copy until it is saved from the chat side.
func (s *Server) handleSaveRoleLibrary(w http.ResponseWriter, r *http.Request) {
	lib := s.roleLibraryPath()
	if lib == "" {
		writeError(w, http.StatusConflict, "роли задаёт спецификация проекта: библиотека ролей недоступна")
		return
	}
	var req rolesRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Roles == nil {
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
			Reasoning: strings.TrimSpace(form.Reasoning),
			Limits:    form.Limits,
		})
	}
	if err := doc.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := rollib.Save(lib, doc); err != nil {
		writeError(w, http.StatusInternalServerError, "не удалось сохранить библиотеку: "+err.Error())
		return
	}
	s.journal.Record(confirmSlot, agentlog.KindRolesUpdated, map[string]string{"path": lib})
	writeJSON(w, http.StatusOK, map[string]string{"path": lib, "note": "библиотека сохранена"})
}
