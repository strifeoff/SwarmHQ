// Package chatgpt implements a client for the private ChatGPT subscription
// backend (chatgpt.com/backend-api/codex): the Responses API form of the
// requests, the subscription tokens of internal/chatgptauth as the Bearer
// credential, and the Server-Sent Event stream of the response events. The
// requests it authorises spend the ChatGPT subscription limit, not API
// credits; the wire form is the one the official Codex CLI uses.
package chatgpt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"agentum/internal/chatgptauth"
	"agentum/internal/core"
)

const (
	// DefaultBaseURL is the ChatGPT subscription backend the Codex CLI
	// answers on; /responses is requested under it.
	DefaultBaseURL = "https://chatgpt.com/backend-api/codex"
	// DefaultOriginator is the originator header the Codex CLI sends.
	DefaultOriginator = "codex_cli_rs"
	// modelsClientVersion is the client_version query the /models endpoint
	// of the subscription backend requires, like the Codex CLI sends its own.
	// The backend gates its catalog on it: 0.x versions see an old or empty
	// list, 1.0.0 sees the full one with the newest models first.
	modelsClientVersion = "1.0.0"
	// maxResponse bounds one buffered response.
	maxResponse = 4 << 20
	// maxStreamLine bounds one Server-Sent Event line.
	maxStreamLine = 8 << 20
)

// Config describes one ChatGPT-subscription provider. Auth supplies and
// refreshes the subscription tokens; it is required.
type Config struct {
	RequiredBinding string
	Auth            *chatgptauth.Store
	BaseURL         string
	Originator      string
	// HTTP and Stream override the clients, for the tests.
	HTTP   *http.Client
	Stream *http.Client
}

// Client talks to the ChatGPT subscription backend. The method set matches
// openai.Client, so the provider registry routes it like any other provider
// and the usage middleware accounts it through ChatStreamUsage.
type Client struct {
	requiredBinding string
	base            string
	originator      string
	auth            *chatgptauth.Store
	http            *http.Client
	stream          *http.Client
}

// New validates the configuration and builds the client. A bare origin uses
// the default backend root.
func New(cfg Config) (*Client, error) {
	if cfg.Auth == nil {
		return nil, errors.New("chatgpt: хранилище токенов не задано")
	}
	base := strings.TrimSpace(cfg.BaseURL)
	if base == "" {
		base = DefaultBaseURL
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || strings.ContainsAny(base, "?#") || u.Hostname() == "" {
		return nil, errors.New("chatgpt: ожидается HTTP(S)-адрес бэкенда без учётных данных, запроса, или фрагмента")
	}
	originator := strings.TrimSpace(cfg.Originator)
	if originator == "" {
		originator = DefaultOriginator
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
				IdleConnTimeout: 30 * time.Second,
			},
			CheckRedirect: stop,
		}
	}
	return &Client{
		requiredBinding: cfg.RequiredBinding,
		base:            strings.TrimRight(u.String(), "/"),
		originator:      originator,
		auth:            cfg.Auth,
		http:            httpClient,
		stream:          streamClient,
	}, nil
}

// do sends one authenticated request to the backend and returns the response,
// which the caller closes. The subscription token is refreshed on demand
// before every request, so an expired access token never reaches the server.
func (c *Client) do(ctx context.Context, method, path string, input interface{}, accept string, client *http.Client) (*http.Response, error) {
	tokens, err := c.auth.ValidToken(ctx)
	if err != nil {
		return nil, err
	}
	if c.requiredBinding != "" && tokens.Binding() != c.requiredBinding {
		return nil, errors.New("chatgpt: аккаунт на узле изменился")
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
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	req.Header.Set("Authorization", "Bearer "+tokens.AccessToken)
	req.Header.Set("originator", c.originator)
	if tokens.AccountID != "" {
		req.Header.Set("chatgpt-account-id", tokens.AccountID)
	}
	return client.Do(req)
}

// Models asks the backend for its model list; the subscription backend keeps
// the catalog under /models, and like the Codex CLI it expects the client
// version in the query. The answer arrives in the OpenAI catalog shape or in
// the Codex slug shape; both parse.
func (c *Client) Models(ctx context.Context) ([]string, error) {
	resp, err := c.do(ctx, http.MethodGet, "/models?client_version="+modelsClientVersion, nil, "application/json", c.http)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("chatgpt: GET /models: %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxResponse {
		return nil, errors.New("chatgpt: ответ слишком велик")
	}
	var result struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models []struct {
			ID   string `json:"id"`
			Slug string `json:"slug"`
		} `json:"models"`
	}
	if err := json.Unmarshal(b, &result); err != nil {
		return nil, fmt.Errorf("chatgpt: decode /models: %w", err)
	}
	// The subscription backend answers in the OpenAI catalog shape or in
	// the Codex catalog shape (slugs); both are accepted.
	var ids []string
	for _, m := range result.Data {
		if m.ID != "" {
			ids = append(ids, m.ID)
		}
	}
	for _, m := range result.Models {
		if id := m.ID; id != "" {
			ids = append(ids, id)
		} else if m.Slug != "" {
			ids = append(ids, m.Slug)
		}
	}
	if len(ids) == 0 {
		return nil, errors.New("chatgpt: нет списка моделей")
	}
	sortModels(ids)
	return ids, nil
}

// sortModels orders the catalog newest first: the version digits inside a
// slug decide (gpt-6.3-astra before gpt-6-astra), and slugs without a
// version (gpt-reserve, codex-auto-review) keep their relative order after
// the versioned ones, so the newest models load first whatever order the
// backend answers in.
func sortModels(ids []string) {
	sort.SliceStable(ids, func(i, j int) bool {
		vi, oki := slugVersion(ids[i])
		vj, okj := slugVersion(ids[j])
		switch {
		case oki && okj:
			for k := 0; k < len(vi) && k < len(vj); k++ {
				if vi[k] != vj[k] {
					return vi[k] > vj[k]
				}
			}
			return len(vi) > len(vj)
		case oki:
			return true
		default:
			return false
		}
	})
}

// slugVersion pulls the first numeric run out of a model slug: "gpt-6.3-astra"
// gives [6 3], "gpt-6-astra" gives [6]; a slug without digits has no version.
func slugVersion(slug string) ([]int, bool) {
	for i := 0; i < len(slug); {
		if slug[i] < '0' || slug[i] > '9' {
			i++
			continue
		}
		j := i
		for j < len(slug) && ((slug[j] >= '0' && slug[j] <= '9') || slug[j] == '.') {
			j++
		}
		end := j
		if end > i && slug[end-1] == '.' {
			end--
		}
		var nums []int
		for _, part := range strings.Split(slug[i:end], ".") {
			n, err := strconv.Atoi(part)
			if err != nil {
				return nil, false
			}
			nums = append(nums, n)
		}
		if len(nums) > 0 {
			return nums, true
		}
		i = j
	}
	return nil, false
}

// Chat requests a whole reply. It reuses ChatStream and returns the
// accumulated text.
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

// ChatStream requests a streamed completion and reports every fragment
// through onEvent until the stream ends.
func (c *Client) ChatStream(ctx context.Context, model string, messages []core.Message, tools []core.ToolSpec, onEvent func(core.StreamEvent) error) error {
	return c.ChatStreamUsage(ctx, model, messages, tools, onEvent, nil)
}
