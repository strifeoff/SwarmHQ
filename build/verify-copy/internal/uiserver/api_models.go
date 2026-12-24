package uiserver

// This file holds the model list endpoint: the form asks the server to fetch
// the models one provider serves, the way an editor reads its model source.
// The fetch goes through the same OpenAI-compatible client as the chat, so
// the endpoint rules — HTTP(S) only, no proxy, no redirects — apply here too.

import (
	"context"
	"net/http"
	"os"
	"strings"
	"time"

	"agentum/internal/providers/anthropic"
	"agentum/internal/providers/openai"
)

// modelsTimeout bounds the fetch of one model list.
var modelsTimeout = 20 * time.Second

// providerModelsRequest is the body of /api/providers/models: the endpoint
// of one provider, the API key environment variable, and — for an unsaved
// or stored key — the provider name and the raw key typed in the form. The
// raw key travels only to the loopback server and is never written anywhere.
type providerModelsRequest struct {
	Endpoint  string  `json:"endpoint"`
	APIKeyEnv string  `json:"apiKeyEnv"`
	Provider  string  `json:"provider,omitempty"`
	APIKey    *string `json:"apiKey,omitempty"`
	// Auth names the protocol of the provider when the form knows it:
	// "anthropic" fetches through the Messages API client; empty means the
	// OpenAI-compatible client.
	Auth string `json:"auth,omitempty"`
}

// resolveKey picks the Bearer key of the fetch: the raw key of the form when
// it is present, the stored key of the named provider otherwise, empty when
// there is none.
func (s *Server) resolveKey(req providerModelsRequest) string {
	if req.APIKey != nil {
		return strings.TrimSpace(*req.APIKey)
	}
	if s.keystore != nil && req.Provider != "" {
		return s.keystore.Get(req.Provider)
	}
	return ""
}

// handleProviderModels fetches the model list of one provider and returns the
// identifiers it serves. A server that does not answer is a bad gateway, not
// a crash: the form shows the message and keeps editing. A missing key is
// reported before the request, and a refused authorization gets the hint
// about the API key, so the 401 of a server that wants one explains itself.
func (s *Server) handleProviderModels(w http.ResponseWriter, r *http.Request) {
	var req providerModelsRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Endpoint = strings.TrimSpace(req.Endpoint)
	req.APIKeyEnv = strings.TrimSpace(req.APIKeyEnv)
	req.Provider = strings.TrimSpace(req.Provider)
	if req.Auth != "" && req.Auth != "anthropic" {
		writeError(w, http.StatusBadRequest, "неизвестный способ авторизации: "+req.Auth)
		return
	}
	// The Anthropic provider carries its own API root: an absent endpoint
	// means the default, like in the settings.
	if req.Auth == "anthropic" && req.Endpoint == "" {
		req.Endpoint = anthropic.DefaultAPIURL
	}
	if req.Endpoint == "" {
		writeError(w, http.StatusBadRequest, "не указан адрес сервера")
		return
	}
	key := s.resolveKey(req)
	if req.APIKeyEnv != "" && os.Getenv(req.APIKeyEnv) == "" && key == "" {
		writeError(w, http.StatusBadRequest, "переменная окружения "+req.APIKeyEnv+" не задана и ключ не введён: вставьте ключ в поле «API-ключ» или задайте переменную")
		return
	}
	if req.Auth == "anthropic" {
		client, err := anthropic.New(anthropic.Config{
			Endpoint:   req.Endpoint,
			APIKeyEnv:  req.APIKeyEnv,
			APIKeyFunc: func() string { return key },
		})
		if err != nil {
			writeError(w, http.StatusBadRequest, "некорректный адрес: "+err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), modelsTimeout)
		defer cancel()
		models, err := client.Models(ctx)
		if err != nil {
			writeError(w, http.StatusBadGateway, modelsError(req.APIKeyEnv, err))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"models": models})
		return
	}
	client, err := openai.New(openai.Config{
		Endpoint:   req.Endpoint,
		APIKeyEnv:  req.APIKeyEnv,
		APIKeyFunc: func() string { return key },
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "некорректный адрес: "+err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), modelsTimeout)
	defer cancel()
	models, err := client.Models(ctx)
	if err != nil {
		writeError(w, http.StatusBadGateway, modelsError(req.APIKeyEnv, err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models})
}

// modelsError turns a fetch failure into a message the form can show: a
// refused authorization gets the hint about the API key, anything else is
// reported as it is.
func modelsError(apiKeyEnv string, err error) string {
	msg := err.Error()
	if strings.Contains(msg, "401") || strings.Contains(msg, "403") {
		hint := "сервер отклонил запрос: ему нужен API-ключ"
		if apiKeyEnv != "" {
			hint += " — проверьте, что значение переменной " + apiKeyEnv + " совпадает с ключом сервера, или вставьте ключ в поле «API-ключ»"
		} else {
			hint += " — вставьте ключ в поле «API-ключ» карточки провайдера"
		}
		return hint + " (" + msg + ")"
	}
	return "сервер моделей не ответил: " + msg
}
