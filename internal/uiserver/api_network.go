package uiserver

import (
	"net/http"

	"agentum/internal/network"
)

func (s *Server) networkPair(w http.ResponseWriter, r *http.Request) {
	var a network.PairAction
	if !decodeJSON(w, r, &a) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	result, err := s.network.Pair(r.Context(), r.PathValue("op"), a)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, result)
}

func (s *Server) networkState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.network.View(r.Context()))
}
func (s *Server) networkSave(w http.ResponseWriter, r *http.Request) {
	var c network.Config
	if !decodeJSON(w, r, &c) {
		return
	}
	var err error
	if r.URL.Path == "/api/network/test" {
		err = s.network.Test(r.Context(), c)
	} else {
		err = s.network.Save(c)
	}
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
func (s *Server) networkDiscover(w http.ResponseWriter, r *http.Request) {
	models, notes := s.network.Discover(r.Context())
	writeJSON(w, 200, map[string]any{"models": models, "notes": notes})
}
