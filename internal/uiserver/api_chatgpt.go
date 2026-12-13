package uiserver

// This file holds the ChatGPT subscription sign-in behind the provider form:
// the status of the stored tokens, the browser login the interface starts,
// and the logout that forgets them. The tokens never travel through the
// settings file; they live in the token store of the run.

import (
	"context"
	"net/http"
	"time"

	"agentum/internal/chatgptauth"
	"agentum/internal/providers/chatgpt"
)

// chatgptView is the payload of GET /api/chatgpt/status: what the interface
// shows on the ChatGPT provider card. Tokens never appear in it — only the
// account facts and the expiry.
type chatgptView struct {
	LoggedIn  bool   `json:"loggedIn"`
	Source    string `json:"source,omitempty"`
	Account   string `json:"account,omitempty"`
	Plan      string `json:"plan,omitempty"`
	Email     string `json:"email,omitempty"`
	ExpiresAt string `json:"expiresAt,omitempty"`
	Busy      bool   `json:"busy,omitempty"`
	Error     string `json:"error,omitempty"`
}

// handleChatGPTStatus reports the sign-in state of the ChatGPT provider.
func (s *Server) handleChatGPTStatus(w http.ResponseWriter, _ *http.Request) {
	if s.chatgptAuth == nil {
		writeError(w, http.StatusConflict, "вход ChatGPT недоступен в этом запуске")
		return
	}
	s.chatgptMu.Lock()
	busy, loginErr := s.chatgptBusy, s.chatgptErr
	s.chatgptMu.Unlock()
	view := chatgptView{Busy: busy, Error: loginErr}
	if tokens, ok := s.chatgptAuth.Tokens(); ok {
		view.LoggedIn = true
		view.Source = s.chatgptAuth.Source()
		view.Account = tokens.AccountID
		view.Plan = tokens.Plan
		view.Email = tokens.Email
		if !tokens.ExpiresAt.IsZero() {
			view.ExpiresAt = tokens.ExpiresAt.Format(time.RFC3339)
		}
	}
	writeJSON(w, http.StatusOK, view)
}

// handleChatGPTLogin starts the browser sign-in in the background: the
// authorize page opens in the system browser, and the interface learns the
// outcome by polling the status. A second login while one runs is refused.
func (s *Server) handleChatGPTLogin(w http.ResponseWriter, r *http.Request) {
	if s.chatgptAuth == nil {
		writeError(w, http.StatusConflict, "вход ChatGPT недоступен в этом запуске")
		return
	}
	s.chatgptMu.Lock()
	if s.chatgptBusy {
		s.chatgptMu.Unlock()
		writeError(w, http.StatusConflict, "вход уже выполняется — дождитесь завершения в браузере")
		return
	}
	s.chatgptBusy, s.chatgptErr = true, ""
	s.chatgptMu.Unlock()
	store := s.chatgptAuth
	go func() {
		// The request context ends with the HTTP answer; the sign-in outlives
		// it, so it rides on a detached context and only its own timeout ends.
		_, err := store.Login(context.WithoutCancel(r.Context()), chatgptauth.LoginOptions{})
		s.chatgptMu.Lock()
		s.chatgptBusy = false
		if err != nil {
			s.chatgptErr = err.Error()
		}
		s.chatgptMu.Unlock()
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true, "note": "браузер открыт — завершите вход в ChatGPT"})
}

// handleChatGPTLogout forgets the tokens of this run; the Codex CLI login,
// when it is the source, is left to the Codex CLI.
func (s *Server) handleChatGPTLogout(w http.ResponseWriter, _ *http.Request) {
	if s.chatgptAuth == nil {
		writeError(w, http.StatusConflict, "вход ChatGPT недоступен в этом запуске")
		return
	}
	if err := s.chatgptAuth.Logout(); err != nil {
		writeError(w, http.StatusInternalServerError, "не удалось выйти: "+err.Error())
		return
	}
	s.chatgptMu.Lock()
	s.chatgptErr = ""
	s.chatgptMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]string{"note": "выход выполнен"})
}

// handleChatGPTModels asks the subscription backend for its model catalog
// and returns the identifiers, so the provider card fills its chips with the
// models the subscription really serves.
func (s *Server) handleChatGPTModels(w http.ResponseWriter, r *http.Request) {
	if s.chatgptAuth == nil {
		writeError(w, http.StatusConflict, "вход ChatGPT недоступен в этом запуске")
		return
	}
	client, err := chatgpt.New(chatgpt.Config{Auth: s.chatgptAuth})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "клиент ChatGPT: "+err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	models, err := client.Models(ctx)
	if err != nil {
		writeError(w, http.StatusBadGateway, "не удалось получить список моделей: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models})
}
