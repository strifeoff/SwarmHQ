package uiserver

// This file holds the Qwen sign-in behind the provider form: the status of
// the stored tokens, the device-code browser login the interface starts, the
// logout, and the model catalog of the DashScope compatible API. The tokens
// never travel through the settings file; they live in the token store of
// the run.

import (
	"context"
	"net/http"
	"time"

	"agentum/internal/providers/openai"
	"agentum/internal/providers/resolver"
	"agentum/internal/qwenauth"
)

// qwenView is the payload of GET /api/qwen/status: what the interface shows
// on the Qwen provider card. Tokens never appear in it — only the sign-in
// facts, the user code of a running login, and the expiry.
type qwenView struct {
	LoggedIn        bool   `json:"loggedIn"`
	Source          string `json:"source,omitempty"`
	ResourceURL     string `json:"resourceUrl,omitempty"`
	ExpiresAt       string `json:"expiresAt,omitempty"`
	UserCode        string `json:"userCode,omitempty"`
	VerificationURI string `json:"verificationUri,omitempty"`
	Busy            bool   `json:"busy,omitempty"`
	Error           string `json:"error,omitempty"`
}

// handleQwenStatus reports the sign-in state of the Qwen provider.
func (s *Server) handleQwenStatus(w http.ResponseWriter, _ *http.Request) {
	if s.qwenAuth == nil {
		writeError(w, http.StatusConflict, "вход Qwen недоступен в этом запуске")
		return
	}
	s.qwenMu.Lock()
	busy, loginErr := s.qwenBusy, s.qwenErr
	s.qwenMu.Unlock()
	view := qwenView{Busy: busy, Error: loginErr}
	if userCode, uri := s.qwenAuth.LoginInfo(); userCode != "" {
		view.UserCode, view.VerificationURI = userCode, uri
	}
	if tokens, ok := s.qwenAuth.Tokens(); ok {
		view.LoggedIn = true
		view.Source = s.qwenAuth.Source()
		view.ResourceURL = tokens.ResourceURL
		if !tokens.ExpiresAt.IsZero() {
			view.ExpiresAt = tokens.ExpiresAt.Format(time.RFC3339)
		}
	}
	writeJSON(w, http.StatusOK, view)
}

// handleQwenLogin starts the device-code sign-in in the background: the
// verification page opens in the system browser, and the interface learns
// the outcome by polling the status. A second login while one runs is
// refused.
func (s *Server) handleQwenLogin(w http.ResponseWriter, r *http.Request) {
	if s.qwenAuth == nil {
		writeError(w, http.StatusConflict, "вход Qwen недоступен в этом запуске")
		return
	}
	s.qwenMu.Lock()
	if s.qwenBusy {
		s.qwenMu.Unlock()
		writeError(w, http.StatusConflict, "вход уже выполняется — дождитесь завершения в браузере")
		return
	}
	s.qwenBusy, s.qwenErr = true, ""
	s.qwenMu.Unlock()
	store := s.qwenAuth
	go func() {
		// The request context ends with the HTTP answer; the sign-in outlives
		// it, so it rides on a detached context and only its own timeout ends.
		_, err := store.Login(context.WithoutCancel(r.Context()), qwenauth.LoginOptions{})
		s.qwenMu.Lock()
		s.qwenBusy = false
		if err != nil {
			s.qwenErr = err.Error()
		}
		s.qwenMu.Unlock()
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true, "note": "браузер открыт — подтвердите вход в Qwen"})
}

// handleQwenLogout forgets the tokens of this run; the Qwen Code CLI login,
// when it is the source, is left to the Qwen Code CLI.
func (s *Server) handleQwenLogout(w http.ResponseWriter, _ *http.Request) {
	if s.qwenAuth == nil {
		writeError(w, http.StatusConflict, "вход Qwen недоступен в этом запуске")
		return
	}
	if err := s.qwenAuth.Logout(); err != nil {
		writeError(w, http.StatusInternalServerError, "не удалось выйти: "+err.Error())
		return
	}
	s.qwenMu.Lock()
	s.qwenErr = ""
	s.qwenMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]string{"note": "выход выполнен"})
}

// handleQwenModels asks the DashScope compatible API for its model catalog
// with the sign-in token, so the provider card fills its chips with the
// models the sign-in really serves.
func (s *Server) handleQwenModels(w http.ResponseWriter, r *http.Request) {
	if s.qwenAuth == nil {
		writeError(w, http.StatusConflict, "вход Qwen недоступен в этом запуске")
		return
	}
	client, err := openai.New(openai.Config{
		Endpoint: resolver.QwenAPIURL,
		APIKeyCtxFunc: func(ctx context.Context) (string, error) {
			tokens, err := s.qwenAuth.ValidToken(ctx)
			if err != nil {
				return "", err
			}
			return tokens.AccessToken, nil
		},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "клиент Qwen: "+err.Error())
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
