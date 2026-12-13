// Package qwenauth holds the OAuth tokens of a Qwen sign-in and performs the
// browser sign-in: the device-code flow (RFC 8628) against auth.qwen.ai, the
// flow the Qwen Code CLI uses, so the requests it authorises spend the Qwen
// limit instead of API credits. Unlike the ChatGPT flow there is no local
// callback server: the user confirms in the browser and this side polls the
// token endpoint. The tokens live in the state directory of the run, next to
// the keystore, with owner-only permissions; the settings file never carries
// a secret. When the run holds no tokens of its own, a sign-in made by the
// Qwen Code CLI (~/.qwen/subscription_credentials.json) is picked up as a
// read-only source.
package qwenauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agentum/internal/chatgptauth"
)

const (
	// FileName is the token file inside the state directory.
	FileName = "qwen-auth.json"
	// DefaultIssuer is the OAuth host of the Qwen sign-in, the one the Qwen
	// Code CLI stores in its credential file.
	DefaultIssuer = "https://auth.qwen.ai"
	// DefaultClientID is the public client of the Qwen Code CLI; the flow is
	// its own, so no separately registered client exists.
	DefaultClientID = "qwen-code-cli"
	// defaultScope is the scope set the Qwen Code CLI asks for.
	defaultScope = "model:invoke profile:read"
	// loginTimeout bounds the whole browser sign-in; the issuer's device
	// codes live 600 s, so the wait covers the full code lifetime.
	loginTimeout = 10 * time.Minute
	// pollInterval is the delay between two device-token polls; slow_down
	// answers grow it.
	pollInterval = 5 * time.Second
	// refreshMargin refreshes the access token this long before it expires.
	refreshMargin = 60 * time.Second
	// userAgent rides every request: the issuer's edge refuses the default
	// Go client agent, the way it refuses curl.
	userAgent = "qwen-code/1.0 agentum"
	// maxTokenResponse bounds one token endpoint answer.
	maxTokenResponse = 1 << 20
	// qwenCredsRel is the credential file of the Qwen Code CLI in the home,
	// the same one the CLI keeps; QWEN_HOME moves the directory.
	qwenCredsRel = "subscription_credentials.json"
)

// ErrNotLoggedIn reports that no Qwen tokens exist yet; the caller turns it
// into a prompt to sign in through the browser.
var ErrNotLoggedIn = errors.New("qwenauth: нужен вход через браузер — выполните вход в карточке провайдера")

// Tokens is one Qwen sign-in. ResourceURL names the OpenAI-compatible API
// root when the token answer carries one; an empty one falls back to the
// subscription endpoint of the issuer.
type Tokens struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	ResourceURL  string    `json:"resource_url,omitempty"`
	Scope        string    `json:"scope,omitempty"`
	ExpiresAt    time.Time `json:"expires_at,omitempty"`
}

// The sources a Store reports: its own file or the Qwen Code CLI login.
const (
	SourceAgentum = "agentum"
	SourceQwenCLI = "qwen-cli"
)

// Store is the token storage of one run: the token file of the state
// directory with a read-only fallback to the Qwen Code CLI login. It is safe
// for concurrent use; the refresh serialises on the mutex.
type Store struct {
	path     string
	qwenPath string
	issuer   string
	clientID string
	scope    string
	http     *http.Client

	mu       sync.Mutex
	tokens   Tokens
	source   string
	userCode string
	verifURI string
}

// Load reads the token file of the state directory dir. A missing file is an
// empty store; when the run holds no tokens of its own, the Qwen Code CLI
// login (~/.qwen/oauth_creds.json, or $QWEN_HOME/oauth_creds.json) is picked
// up when it exists. A broken file is an error, so the caller can report it
// instead of silently losing the login.
func Load(dir string) (*Store, error) {
	s := &Store{
		path:     filepath.Join(dir, FileName),
		issuer:   DefaultIssuer,
		clientID: DefaultClientID,
		scope:    defaultScope,
	}
	s.qwenPath = qwenCredsPath()
	if data, err := os.ReadFile(s.path); err == nil {
		var t Tokens
		if err := json.Unmarshal(data, &t); err != nil {
			return nil, fmt.Errorf("qwenauth: decode %s: %w", s.path, err)
		}
		s.tokens, s.source = t, SourceAgentum
		return s, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("qwenauth: read %s: %w", s.path, err)
	}
	if s.qwenPath != "" {
		if t, baseURL, clientID, err := readQwenCLILogin(s.qwenPath); err == nil {
			s.tokens, s.source = t, SourceQwenCLI
			// The credential file names its own issuer and client; the store
			// speaks the very pair the CLI uses.
			if strings.TrimSpace(baseURL) != "" {
				s.issuer = strings.TrimSpace(baseURL)
			}
			if strings.TrimSpace(clientID) != "" {
				s.clientID = strings.TrimSpace(clientID)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("qwenauth: read %s: %w", s.qwenPath, err)
		}
	}
	return s, nil
}

// qwenCredsPath is the token file of the Qwen Code CLI: $QWEN_HOME when set,
// else the .qwen directory of the home.
func qwenCredsPath() string {
	if home := os.Getenv("QWEN_HOME"); home != "" {
		return filepath.Join(home, qwenCredsRel)
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(h, ".qwen", qwenCredsRel)
}

// readQwenCLILogin reads the credential file of the Qwen Code CLI: the
// tokens ride under "tokens" and the expiry is a millisecond timestamp
// under "expiresAt"; the baseUrl and clientId of the file win over the
// defaults so the store speaks the very issuer the CLI uses.
func readQwenCLILogin(path string) (Tokens, string, string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Tokens{}, "", "", err
	}
	var doc struct {
		BaseURL  string `json:"baseUrl"`
		ClientID string `json:"clientId"`
		Tokens   struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			Scope        string `json:"scope"`
			ExpiresAt    int64  `json:"expiresAt"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return Tokens{}, "", "", err
	}
	if doc.Tokens.AccessToken == "" {
		return Tokens{}, "", "", os.ErrNotExist
	}
	t := Tokens{
		AccessToken:  doc.Tokens.AccessToken,
		RefreshToken: doc.Tokens.RefreshToken,
		Scope:        doc.Tokens.Scope,
	}
	if doc.Tokens.ExpiresAt > 0 {
		t.ExpiresAt = time.UnixMilli(doc.Tokens.ExpiresAt)
	}
	return t, doc.BaseURL, doc.ClientID, nil
}

// Tokens returns the current tokens and whether any exist.
func (s *Store) Tokens() (Tokens, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tokens.AccessToken == "" {
		return Tokens{}, false
	}
	return s.tokens, true
}

// Source reports where the tokens came from: SourceAgentum, SourceQwenCLI, or
// "" when there is no sign-in.
func (s *Store) Source() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.source
}

// LoginInfo reports the user code and the verification URI of the sign-in
// that runs right now, so the interface can show them when the browser did
// not open. Both are empty between logins.
func (s *Store) LoginInfo() (userCode, verificationURI string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.userCode, s.verifURI
}

// Set stores the tokens of a sign-in and persists them to the token file of
// the state directory, replacing a Qwen Code CLI source.
func (s *Store) Set(t Tokens) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.AccessToken == "" {
		return errors.New("qwenauth: empty access token")
	}
	s.tokens, s.source = t, SourceAgentum
	return s.save()
}

// Logout removes the token file of this run; the Qwen Code CLI login, when it
// is the source, is left untouched — it belongs to the Qwen Code CLI.
func (s *Store) Logout() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens, s.source = Tokens{}, ""
	if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("qwenauth: remove %s: %w", s.path, err)
	}
	return nil
}

// ValidToken returns a usable access token, refreshing it first when it is
// within the refresh margin of expiry. It returns ErrNotLoggedIn when no
// sign-in exists, and the refresh error when the refresh token is gone or
// rejected.
func (s *Store) ValidToken(ctx context.Context) (Tokens, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tokens.AccessToken == "" {
		return Tokens{}, ErrNotLoggedIn
	}
	if s.tokens.ExpiresAt.IsZero() || time.Until(s.tokens.ExpiresAt) > refreshMargin {
		return s.tokens, nil
	}
	if s.tokens.RefreshToken == "" {
		return Tokens{}, fmt.Errorf("qwenauth: токен истёк, а обновлять нечем — войдите заново: %w", ErrNotLoggedIn)
	}
	return s.refreshLocked(ctx)
}

// Refresh exchanges the refresh token for a new access token and persists
// the result.
func (s *Store) Refresh(ctx context.Context) (Tokens, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tokens.RefreshToken == "" {
		return Tokens{}, ErrNotLoggedIn
	}
	return s.refreshLocked(ctx)
}

// refreshLocked performs the grant_type=refresh_token exchange; the caller
// holds the mutex.
func (s *Store) refreshLocked(ctx context.Context) (Tokens, error) {
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("client_id", s.clientID)
	form.Set("refresh_token", s.tokens.RefreshToken)
	t, err := s.tokenRequest(ctx, form, s.tokens)
	if err != nil {
		return Tokens{}, err
	}
	s.tokens, s.source = t, SourceAgentum
	if err := s.save(); err != nil {
		return Tokens{}, err
	}
	return t, nil
}

// tokenRequest posts one token-endpoint form and folds the answer into the
// tokens, keeping the previous refresh token and resource URL when the
// answer omits them.
func (s *Store) tokenRequest(ctx context.Context, form url.Values, prev Tokens) (Tokens, error) {
	endpoint := strings.TrimRight(s.issuer, "/") + "/api/oauth/token"
	client := s.http
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Tokens{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		return Tokens{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenResponse+1))
	if err != nil {
		return Tokens{}, err
	}
	if len(body) > maxTokenResponse {
		return Tokens{}, errors.New("qwenauth: ответ токенов слишком велик")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Tokens{}, fmt.Errorf("qwenauth: %s: %s", endpoint, strings.TrimSpace(firstLine(string(body))))
	}
	var doc struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ResourceURL  string `json:"resource_url"`
		Scope        string `json:"scope"`
		ExpiresIn    int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return Tokens{}, fmt.Errorf("qwenauth: decode token answer: %w", err)
	}
	if doc.AccessToken == "" {
		return Tokens{}, errors.New("qwenauth: ответ токенов без access_token")
	}
	t := Tokens{
		AccessToken:  doc.AccessToken,
		RefreshToken: doc.RefreshToken,
		ResourceURL:  doc.ResourceURL,
		Scope:        doc.Scope,
	}
	if t.RefreshToken == "" {
		t.RefreshToken = prev.RefreshToken
	}
	if t.ResourceURL == "" {
		t.ResourceURL = prev.ResourceURL
	}
	if doc.ExpiresIn > 0 {
		t.ExpiresAt = time.Now().Add(time.Duration(doc.ExpiresIn) * time.Second)
	} else {
		t.ExpiresAt = prev.ExpiresAt
	}
	return t, nil
}

// save writes the whole token file with owner-only permissions.
func (s *Store) save() error {
	data, err := json.MarshalIndent(s.tokens, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("qwenauth: mkdir: %w", err)
	}
	if err := os.WriteFile(s.path, data, 0o600); err != nil {
		return fmt.Errorf("qwenauth: write %s: %w", s.path, err)
	}
	// WriteFile keeps the permissions of an existing file; enforce them.
	return os.Chmod(s.path, 0o600)
}

// firstLine cuts the first line of a failure body, the way the interface
// shows it.
func firstLine(s string) string {
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		return s[:idx]
	}
	return s
}

// LoginOptions customises the browser sign-in; the zero value signs in
// against the defaults with the system browser.
type LoginOptions struct {
	// OpenURL opens the verification page; nil opens the system browser.
	OpenURL func(string) error
	// HTTP overrides the client of the token exchange.
	HTTP *http.Client
	// PollInterval overrides the delay between two device-token polls.
	PollInterval time.Duration
}

// errPending marks the poll answer "the user has not confirmed yet".
var errPending = errors.New("pending")

// Login runs the device-code sign-in: it asks the issuer for a device code,
// opens the verification page in the browser, polls the token endpoint until
// the user confirms, and stores the tokens. The context cancels the wait.
// While it runs, LoginInfo reports the user code and the page.
func (s *Store) Login(ctx context.Context, opts LoginOptions) (Tokens, error) {
	verifier, err := pkceVerifier()
	if err != nil {
		return Tokens{}, err
	}
	client := opts.HTTP
	if client == nil {
		client = s.http
	}
	if client == nil {
		client = http.DefaultClient
	}
	form := url.Values{}
	form.Set("client_id", s.clientID)
	form.Set("scope", s.scope)
	form.Set("code_challenge", pkceChallenge(verifier))
	form.Set("code_challenge_method", "S256")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(s.issuer, "/")+"/api/oauth/device/code", strings.NewReader(form.Encode()))
	if err != nil {
		return Tokens{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		return Tokens{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenResponse))
	if err != nil {
		return Tokens{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Tokens{}, fmt.Errorf("qwenauth: запрос кода входа: %s: %s", resp.Status, strings.TrimSpace(firstLine(string(body))))
	}
	var device struct {
		DeviceCode              string `json:"device_code"`
		UserCode                string `json:"user_code"`
		VerificationURIComplete string `json:"verification_uri_complete"`
		VerificationURI         string `json:"verification_uri"`
	}
	if err := json.Unmarshal(body, &device); err != nil {
		return Tokens{}, fmt.Errorf("qwenauth: decode device answer: %w", err)
	}
	if device.DeviceCode == "" {
		return Tokens{}, errors.New("qwenauth: ответ без device_code")
	}
	verification := device.VerificationURIComplete
	if verification == "" {
		verification = device.VerificationURI
	}
	s.mu.Lock()
	s.userCode, s.verifURI = device.UserCode, verification
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.userCode, s.verifURI = "", ""
		s.mu.Unlock()
	}()

	open := opts.OpenURL
	if open == nil {
		open = chatgptauth.OpenBrowser
	}
	if verification != "" {
		_ = open(verification)
	}

	interval := opts.PollInterval
	if interval <= 0 {
		interval = pollInterval
	}
	waitCtx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	for {
		poll := url.Values{}
		poll.Set("grant_type", "urn:ietf:params:oauth:grant-type:device_code")
		poll.Set("client_id", s.clientID)
		poll.Set("device_code", device.DeviceCode)
		poll.Set("code_verifier", verifier)
		s.mu.Lock()
		prev := s.tokens
		s.mu.Unlock()
		t, err := s.pollToken(waitCtx, client, poll, prev)
		switch {
		case err == nil:
			s.mu.Lock()
			s.tokens, s.source = t, SourceAgentum
			saveErr := s.save()
			s.mu.Unlock()
			if saveErr != nil {
				return Tokens{}, saveErr
			}
			return t, nil
		case errors.Is(err, errPending):
			select {
			case <-waitCtx.Done():
				return Tokens{}, fmt.Errorf("qwenauth: вход не завершён: %w", waitCtx.Err())
			case <-time.After(interval):
			}
		default:
			return Tokens{}, err
		}
	}
}

// pkceVerifier is the RFC 7636 code verifier: 32 random bytes, base64url.
func pkceVerifier() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("qwenauth: PKCE verifier: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// pkceChallenge is the S256 challenge of a verifier.
func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// pollToken posts one device-token poll: the pending answers of RFC 8628 map
// to errPending, anything else is the answer as it is. The success body
// folds the same fields as the token-endpoint answer.
func (s *Store) pollToken(ctx context.Context, client *http.Client, form url.Values, prev Tokens) (Tokens, error) {
	endpoint := strings.TrimRight(s.issuer, "/") + "/api/oauth/token"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Tokens{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		return Tokens{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenResponse))
	if err != nil {
		return Tokens{}, err
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		// slow_down: the caller grows the interval and tries again.
		return Tokens{}, errPending
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var answer struct {
			Error       string `json:"error"`
			Description string `json:"error_description"`
		}
		if json.Unmarshal(body, &answer) == nil {
			switch answer.Error {
			case "authorization_pending", "slow_down":
				return Tokens{}, errPending
			case "access_denied", "expired_token":
				message := answer.Description
				if message == "" {
					message = answer.Error
				}
				return Tokens{}, fmt.Errorf("qwenauth: вход отклонён: %s", message)
			}
		}
		return Tokens{}, fmt.Errorf("qwenauth: опрос токена: %s: %s", resp.Status, strings.TrimSpace(firstLine(string(body))))
	}
	var doc struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ResourceURL  string `json:"resource_url"`
		Scope        string `json:"scope"`
		ExpiresIn    int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return Tokens{}, fmt.Errorf("qwenauth: decode token answer: %w", err)
	}
	if doc.AccessToken == "" {
		return Tokens{}, errors.New("qwenauth: ответ токенов без access_token")
	}
	t := Tokens{
		AccessToken:  doc.AccessToken,
		RefreshToken: doc.RefreshToken,
		ResourceURL:  doc.ResourceURL,
		Scope:        doc.Scope,
	}
	if t.RefreshToken == "" {
		t.RefreshToken = prev.RefreshToken
	}
	if t.ResourceURL == "" {
		t.ResourceURL = prev.ResourceURL
	}
	if doc.ExpiresIn > 0 {
		t.ExpiresAt = time.Now().Add(time.Duration(doc.ExpiresIn) * time.Second)
	}
	return t, nil
}
