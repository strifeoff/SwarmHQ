// Package openai implements a client for OpenAI-compatible chat completion
// APIs: arbitrary HTTP or HTTPS endpoints, optional Bearer tokens taken from
// the environment, and Server-Sent Event streaming.
package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"agentum/internal/core"
)

const (
	// maxResponse bounds one buffered answer.
	maxResponse = 4 << 20
	// maxErrorDetail is how much of a failure body the error message carries.
	maxErrorDetail = 4 << 10
	// maxStreamLine bounds one Server-Sent Event line. A chunk with a very long
	// tool argument still fits, while a broken server cannot exhaust memory.
	maxStreamLine = 8 << 20
)

// Config describes one provider endpoint. APIKeyEnv names the environment
// variable that holds a Bearer token; the token itself is never read from a
// file, and an unset variable simply means no Authorization header.
// APIKeyFunc supplies a Bearer token from elsewhere — the keystore of the
// interface, for instance; the environment variable wins when both are set,
// so rotating a key by exporting it stays possible without a restart.
type Config struct {
	IncludeUsage    bool
	StreamTransport http.RoundTripper
	Endpoint        string
	APIKeyEnv       string
	APIKeyFunc      func() string
	// APIKeyCtxFunc supplies the Bearer token with the request context: the
	// Qwen sign-in refreshes its token on demand, which needs the context.
	// It wins over APIKeyEnv and APIKeyFunc when set.
	APIKeyCtxFunc func(ctx context.Context) (string, error)
}

// Usage is the token accounting one completion reported.
type Usage struct {
	PromptTokens     int
	CompletionTokens int
}

// wireUsage is the usage object of the OpenAI wire format.
type wireUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

type Client struct {
	includeUsage  bool
	windowMu      sync.RWMutex
	windows       map[string]int
	base          string
	apiKeyEnv     string
	apiKeyFunc    func() string
	apiKeyCtxFunc func(ctx context.Context) (string, error)
	http          *http.Client
	// stream serves chat completions. A long answer must not be cut off by an
	// overall timeout, so only the wait for the response head is bounded.
	stream *http.Client
}

// New accepts an API root such as http://localhost:8080/v1 or
// https://api.example.com/v1. A bare origin uses /v1. The scheme must be HTTP
// or HTTPS and the URL must not carry credentials, a query, or a fragment.
// Any host is allowed; "localhost" is dialed as a literal address without
// consulting DNS, and every other host is resolved normally. The client does
// not use a proxy and does not follow redirects.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || strings.ContainsAny(cfg.Endpoint, "?#") || u.Hostname() == "" {
		return nil, errors.New("openai: expected an HTTP(S) API root without credentials, query, or fragment")
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		host = "127.0.0.1"
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	addr := net.JoinHostPort(host, port)
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, addr)
		},
		// The stream watchdog includes the wait for headers. Buffered calls
		// retain the separate client timeout below.
		IdleConnTimeout: 30 * time.Second,
	}
	root := strings.TrimRight(u.String(), "/")
	if strings.Trim(u.Path, "/") == "" {
		root += "/v1"
	}
	stop := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if cfg.StreamTransport == nil {
		cfg.StreamTransport = transport
	}
	return &Client{
		includeUsage:  cfg.IncludeUsage,
		base:          root,
		apiKeyEnv:     cfg.APIKeyEnv,
		apiKeyFunc:    cfg.APIKeyFunc,
		apiKeyCtxFunc: cfg.APIKeyCtxFunc,
		http:          &http.Client{Transport: transport, Timeout: 60 * time.Second, CheckRedirect: stop},
		stream: &http.Client{
			Transport:     cfg.StreamTransport,
			CheckRedirect: stop,
		},
	}, nil
}

// do sends a JSON request and returns the response, which the caller closes.
// The Bearer token is read from the environment on every request, so rotating
// the key does not require a restart.
func (c *Client) do(ctx context.Context, method, path string, input interface{}, client *http.Client) (*http.Response, error) {
	var body io.Reader
	if input != nil {
		b, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.apiKeyCtxFunc != nil {
		key, err := c.apiKeyCtxFunc(ctx)
		if err != nil {
			return nil, err
		}
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
	if c.apiKeyEnv != "" && req.Header.Get("Authorization") == "" {
		if key := os.Getenv(c.apiKeyEnv); key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
	if req.Header.Get("Authorization") == "" && c.apiKeyFunc != nil {
		if key := c.apiKeyFunc(); key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
	return client.Do(req)
}

// errorDetail folds a failure body into a readable suffix: the OpenAI-style
// error.message or detail field when the body carries one, otherwise the
// clipped raw text. Local servers explain a 400 only in the body, and a
// status line alone leaves the reason lost.
func errorDetail(body io.Reader) string {
	b, err := io.ReadAll(io.LimitReader(body, maxErrorDetail+1))
	if err != nil || len(b) == 0 {
		return ""
	}
	if len(b) > maxErrorDetail {
		b = b[:maxErrorDetail]
	}
	var doc struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	if json.Unmarshal(b, &doc) == nil {
		for _, msg := range []string{doc.Error.Message, doc.Message, doc.Detail} {
			if msg = strings.TrimSpace(msg); msg != "" {
				return ": " + clipDetail(msg)
			}
		}
	}
	text := strings.TrimSpace(string(b))
	if text == "" {
		return ""
	}
	return ": " + clipDetail(text)
}

// clipDetail cuts a failure text to one readable line.
func clipDetail(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	const max = 300
	if len(s) > max {
		return s[:max] + "…"
	}
	return s
}

func (c *Client) request(ctx context.Context, method, path string, input, output interface{}) error {
	resp, err := c.do(ctx, method, path, input, c.http)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("openai: %s %s: %s%s", method, path, resp.Status, errorDetail(resp.Body))
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return err
	}
	if len(b) > maxResponse {
		return errors.New("openai: response too large")
	}
	if err := json.Unmarshal(b, output); err != nil {
		return fmt.Errorf("openai: decode %s: %w", path, err)
	}
	return nil
}

// Model catalogs differ in how they encode optional limits. Invalid
// metadata must not prevent the provider from listing its models.
type contextNumber int

func (n *contextNumber) UnmarshalJSON(b []byte) error {
	v, err := strconv.Atoi(strings.Trim(string(b), "\""))
	if err == nil && v >= 1024 && v <= 10000000 {
		*n = contextNumber(v)
	}
	return nil
}
func (c *Client) Models(ctx context.Context) ([]string, error) {
	var result struct {
		Data []struct {
			ID            string        `json:"id"`
			Context       contextNumber `json:"context_length"`
			MaxContext    contextNumber `json:"max_context_length"`
			MaxModel      contextNumber `json:"max_model_len"`
			ContextWindow contextNumber `json:"context_window"`
			Nctx          contextNumber `json:"n_ctx"`
			MaxPosition   contextNumber `json:"max_position_embeddings"`
		} `json:"data"`
	}
	if err := c.request(ctx, http.MethodGet, "/models", nil, &result); err != nil {
		return nil, err
	}
	if result.Data == nil {
		return nil, errors.New("openai: missing model list")
	}
	windows := map[string]int{}
	ids := make([]string, len(result.Data))
	for i, m := range result.Data {
		if m.ID == "" {
			return nil, errors.New("openai: missing model ID")
		}
		ids[i] = m.ID
		for _, n := range []contextNumber{m.Nctx, m.MaxModel, m.Context, m.ContextWindow, m.MaxContext, m.MaxPosition} {
			if n > 0 {
				windows[m.ID] = int(n)
				break
			}
		}
	}
	c.windowMu.Lock()
	c.windows = windows
	c.windowMu.Unlock()
	return ids, nil
}

// ContextSize returns metadata cached by the ordinary model health probe.
func (c *Client) ContextSize(id string) int {
	c.windowMu.RLock()
	defer c.windowMu.RUnlock()
	return c.windows[id]
}

// Chat requests a whole reply. It reuses ChatStream, so both paths share
// request building and parsing, and returns the accumulated text.
func (c *Client) Chat(ctx context.Context, model string, messages []core.Message) (string, error) {
	var acc core.Accumulator
	if err := c.ChatStream(ctx, model, messages, nil, acc.Add); err != nil {
		return "", err
	}
	reply, err := acc.Message()
	if err != nil {
		return "", err
	}
	return reply.Content, nil
}
