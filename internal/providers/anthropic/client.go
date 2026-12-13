// Package anthropic speaks the Anthropic Messages API: the /messages request
// with the x-api-key header, the Server-Sent Event stream of its events, and
// the tool-use items they carry. The client implements the same shape as the
// other provider clients, so the Registry wires it without further changes.
package anthropic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"agentum/internal/core"
)

const (
	// DefaultAPIURL is the Anthropic API root; a provider config with an
	// absent endpoint carries it.
	DefaultAPIURL = "https://api.anthropic.com"
	// apiVersion pins the Messages API version the client speaks.
	apiVersion = "2023-06-01"
	// defaultMaxTokens bounds one answer: the Messages API demands the field,
	// and one chat turn never needs more.
	defaultMaxTokens = 8192
	// maxResponse bounds a buffered answer.
	maxResponse = 8 << 20
	// maxStreamLine bounds one SSE line.
	maxStreamLine = 4 << 20
)

// Config describes one Anthropic endpoint. APIKeyEnv names the environment
// variable that holds the x-api-key; APIKeyFunc supplies it from elsewhere —
// the keystore of the interface, for instance. The environment wins.
type Config struct {
	Endpoint   string
	APIKeyEnv  string
	APIKeyFunc func() string
	HTTP       *http.Client
	Stream     *http.Client
}

// Client talks the Anthropic Messages API.
type Client struct {
	base       string
	apiKeyEnv  string
	apiKeyFunc func() string
	http       *http.Client
	stream     *http.Client
}

// New validates the configuration and builds the client. A bare origin uses
// the default API root.
func New(cfg Config) (*Client, error) {
	base := strings.TrimSpace(cfg.Endpoint)
	if base == "" {
		base = DefaultAPIURL
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || strings.ContainsAny(base, "?#") || u.Hostname() == "" {
		return nil, errors.New("anthropic: ожидается HTTP(S)-адрес API без учётных данных, запроса, или фрагмента")
	}
	stop := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	httpClient := cfg.HTTP
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 60 * time.Second, CheckRedirect: stop}
	}
	streamClient := cfg.Stream
	if streamClient == nil {
		// A stream keeps its connection open, so only the wait for the
		// response head is bounded here.
		streamClient = &http.Client{
			Transport: &http.Transport{
				ResponseHeaderTimeout: 120 * time.Second,
				IdleConnTimeout:       30 * time.Second,
			},
			CheckRedirect: stop,
		}
	}
	return &Client{
		base:       strings.TrimRight(u.String(), "/"),
		apiKeyEnv:  strings.TrimSpace(cfg.APIKeyEnv),
		apiKeyFunc: cfg.APIKeyFunc,
		http:       httpClient,
		stream:     streamClient,
	}, nil
}

// apiKey resolves the key: the environment variable wins, then the func.
func (c *Client) apiKey() string {
	if c.apiKeyEnv != "" {
		if v := strings.TrimSpace(os.Getenv(c.apiKeyEnv)); v != "" {
			return v
		}
	}
	if c.apiKeyFunc != nil {
		return strings.TrimSpace(c.apiKeyFunc())
	}
	return ""
}

// do sends one authenticated request to the API and returns the response,
// which the caller closes.
func (c *Client) do(ctx context.Context, method, path string, input interface{}, client *http.Client) (*http.Response, error) {
	key := c.apiKey()
	if key == "" {
		return nil, errors.New("anthropic: API-ключ не задан: вставьте ключ в карточке провайдера")
	}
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
	req.Header.Set("x-api-key", key)
	req.Header.Set("anthropic-version", apiVersion)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return client.Do(req)
}

// Models lists the model identifiers the API serves.
func (c *Client) Models(ctx context.Context) ([]string, error) {
	resp, err := c.do(ctx, http.MethodGet, "/v1/models", nil, c.http)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("anthropic: GET /v1/models: %s: %s", resp.Status, errorText(b))
	}
	var result struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &result); err != nil {
		return nil, fmt.Errorf("anthropic: decode /v1/models: %w", err)
	}
	ids := make([]string, 0, len(result.Data))
	for _, m := range result.Data {
		if m.ID != "" {
			ids = append(ids, m.ID)
		}
	}
	if len(ids) == 0 {
		return nil, errors.New("anthropic: нет списка моделей")
	}
	return ids, nil
}

// Chat sends one request and returns the plain text of the answer.
func (c *Client) Chat(ctx context.Context, model string, messages []core.Message) (string, error) {
	var text string
	err := c.ChatStreamUsage(ctx, model, messages, nil,
		func(ev core.StreamEvent) error {
			if ev.Kind == core.EventText {
				text += ev.Text
			}
			return nil
		}, nil)
	if err != nil {
		return "", err
	}
	return text, nil
}

// ChatStream is ChatStreamUsage without the token accounting.
func (c *Client) ChatStream(ctx context.Context, model string, messages []core.Message, tools []core.ToolSpec, onEvent func(core.StreamEvent) error) error {
	return c.ChatStreamUsage(ctx, model, messages, tools, onEvent, nil)
}
