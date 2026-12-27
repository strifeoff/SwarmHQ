// Package chatgptauth holds the OAuth tokens of a ChatGPT subscription and
// performs the browser sign-in: an authorization-code + PKCE flow against
// auth.openai.com with a local callback server, plus silent refresh of the
// access token. The flow is the one the official Codex CLI uses, so the
// requests it authorises spend the subscription limit instead of API credits.
// The tokens live in the state directory of the run, next to the keystore,
// with owner-only permissions; the settings file never carries a secret. When
// the run holds no tokens of its own, a sign-in made by the Codex CLI
// (~/.codex/auth.json) is picked up as a read-only source, so an existing
// Codex login works without signing in again.
package chatgptauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	// FileName is the token file inside the state directory.
	FileName = "chatgpt-auth.json"
	// DefaultIssuer is the OAuth issuer of the ChatGPT sign-in.
	DefaultIssuer = "https://auth.openai.com"
	// DefaultClientID is the public client of the Codex CLI; the flow is its
	// own, so no separately registered client exists.
	DefaultClientID = "app_EMoamEEZ73f0CkXaXp7hrann"
	// DefaultPort is the loopback port the callback server listens on, the
	// one the Codex CLI uses.
	DefaultPort = 1455
	// defaultScopes is the scope set the Codex CLI asks for.
	defaultScopes = "openid profile email offline_access api.connectors.read api.connectors.invoke"
	// loginTimeout bounds the whole browser sign-in.
	loginTimeout = 5 * time.Minute
	// refreshMargin refreshes the access token this long before it expires.
	refreshMargin = 60 * time.Second
	// maxTokenResponse bounds one token endpoint answer.
	maxTokenResponse = 1 << 20
	// codexAuthRel is the token file of the official Codex CLI in the home.
	codexAuthRel = ".codex/auth.json"
)

// ErrNotLoggedIn reports that no ChatGPT tokens exist yet; the caller turns
// it into a prompt to sign in through the browser.
var ErrNotLoggedIn = errors.New("chatgptauth: нужен вход через браузер — выполните вход в карточке провайдера")

// Tokens is one ChatGPT sign-in: the three OAuth tokens plus what the
// interface shows about the account. AccountID rides in the requests as the
// chatgpt-account-id header.
type Tokens struct {
	IDToken      string    `json:"id_token"`
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	AccountID    string    `json:"account_id,omitempty"`
	Plan         string    `json:"plan,omitempty"`
	Email        string    `json:"email,omitempty"`
	ExpiresAt    time.Time `json:"expires_at,omitempty"`
}

// Binding is stable across token refreshes. Only the local node persists it.
func (t Tokens) Binding() string {
	if t.AccountID == "" || t.AccessToken == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("agentum-personal-v1\x00" + t.AccountID + "\x00" + strings.ToLower(t.Email)))
	return "personal:" + hex.EncodeToString(sum[:])
}

// The sources a Store reports: its own file or the Codex CLI login.
const (
	SourceAgentum = "agentum"
	SourceCodex   = "codex-cli"
)

// Store is the token storage of one run: the token file of the state
// directory with a read-only fallback to the Codex CLI login. It is safe for
// concurrent use; the refresh serialises on the mutex.
type Store struct {
	path      string
	codexPath string
	issuer    string
	clientID  string
	port      int
	http      *http.Client

	mu     sync.Mutex
	tokens Tokens
	source string
}

// Load reads the token file of the state directory dir. A missing file is an
// empty store; when the run holds no tokens of its own, the Codex CLI login
// at ~/.codex/auth.json is picked up when it exists. A broken file is an
// error, so the caller can report it instead of silently losing the login.
func Load(dir string) (*Store, error) {
	s := &Store{
		path:     filepath.Join(dir, FileName),
		issuer:   DefaultIssuer,
		clientID: DefaultClientID,
		port:     DefaultPort,
	}
	if home, err := os.UserHomeDir(); err == nil {
		s.codexPath = filepath.Join(home, codexAuthRel)
	}
	if data, err := os.ReadFile(s.path); err == nil {
		var t Tokens
		if err := json.Unmarshal(data, &t); err != nil {
			return nil, fmt.Errorf("chatgptauth: decode %s: %w", s.path, err)
		}
		s.tokens, s.source = t, SourceAgentum
		return s, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("chatgptauth: read %s: %w", s.path, err)
	}
	if s.codexPath != "" {
		if t, err := readCodexLogin(s.codexPath); err == nil {
			s.tokens, s.source = t, SourceCodex
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("chatgptauth: read %s: %w", s.codexPath, err)
		}
	}
	return s, nil
}

// readCodexLogin parses the auth.json of the official Codex CLI. The file
// keeps the tokens under "tokens"; the account id sits there directly, so no
// JWT parsing is needed for it.
func readCodexLogin(path string) (Tokens, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Tokens{}, err
	}
	var doc struct {
		Tokens struct {
			IDToken      string `json:"id_token"`
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			AccountID    string `json:"account_id"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return Tokens{}, fmt.Errorf("decode %s: %w", path, err)
	}
	if doc.Tokens.AccessToken == "" {
		return Tokens{}, os.ErrNotExist
	}
	t := Tokens{
		IDToken:      doc.Tokens.IDToken,
		AccessToken:  doc.Tokens.AccessToken,
		RefreshToken: doc.Tokens.RefreshToken,
		AccountID:    doc.Tokens.AccountID,
	}
	applyClaims(&t)
	return t, nil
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

// Source reports where the tokens came from: SourceAgentum, SourceCodex, or
// "" when there is no sign-in.
func (s *Store) Source() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.source
}

// Set stores the tokens of a sign-in and persists them to the token file of
// the state directory, replacing a Codex CLI source.
func (s *Store) Set(t Tokens) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.AccessToken == "" {
		return errors.New("chatgptauth: empty access token")
	}
	s.tokens, s.source = t, SourceAgentum
	return s.save()
}

// Logout removes the token file of this run; the Codex CLI login, when it is
// the source, is left untouched — it belongs to the Codex CLI.
func (s *Store) Logout() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens, s.source = Tokens{}, ""
	if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("chatgptauth: remove %s: %w", s.path, err)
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
		return Tokens{}, fmt.Errorf("chatgptauth: токен истёк, а обновлять нечем — войдите заново: %w", ErrNotLoggedIn)
	}
	t, err := s.refreshLocked(ctx)
	if err != nil {
		return Tokens{}, err
	}
	return t, nil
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
	form.Set("scope", "offline_access")
	t, err := s.tokenRequest(ctx, form, s.tokens, s.http)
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
// tokens, keeping the previous refresh token when the answer omits it.
func (s *Store) tokenRequest(ctx context.Context, form url.Values, prev Tokens, client *http.Client) (Tokens, error) {
	endpoint := strings.TrimRight(s.issuer, "/") + "/oauth/token"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Tokens{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if client == nil {
		client = http.DefaultClient
	}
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
		return Tokens{}, errors.New("chatgptauth: ответ токенов слишком велик")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Tokens{}, fmt.Errorf("chatgptauth: %s: %s", endpoint, strings.TrimSpace(firstLine(string(body))))
	}
	var doc struct {
		AccessToken  string `json:"access_token"`
		IDToken      string `json:"id_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return Tokens{}, fmt.Errorf("chatgptauth: decode token answer: %w", err)
	}
	if doc.AccessToken == "" {
		return Tokens{}, errors.New("chatgptauth: ответ токенов без access_token")
	}
	t := Tokens{
		IDToken:      doc.IDToken,
		AccessToken:  doc.AccessToken,
		RefreshToken: doc.RefreshToken,
	}
	if t.RefreshToken == "" {
		t.RefreshToken = prev.RefreshToken
	}
	if t.IDToken == "" {
		t.IDToken = prev.IDToken
	}
	if doc.ExpiresIn > 0 {
		t.ExpiresAt = time.Now().Add(time.Duration(doc.ExpiresIn) * time.Second)
	} else {
		t.ExpiresAt = prev.ExpiresAt
	}
	t.AccountID, t.Plan, t.Email = prev.AccountID, prev.Plan, prev.Email
	applyClaims(&t)
	return t, nil
}

// applyClaims reads what the interface shows from the id_token: the account
// id, the plan, the email, and the expiry. The signature is not verified —
// the values ride back to the issuer in the requests, and the file is the
// owner's own.
func applyClaims(t *Tokens) {
	if t.IDToken == "" {
		return
	}
	parts := strings.Split(t.IDToken, ".")
	if len(parts) != 3 {
		return
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return
	}
	var claims map[string]any
	if json.Unmarshal(payload, &claims) != nil {
		return
	}
	if email, ok := claims["email"].(string); ok {
		t.Email = email
	}
	if exp, ok := claims["exp"].(float64); ok && exp > 0 {
		t.ExpiresAt = time.Unix(int64(exp), 0)
	}
	if auth, ok := claims["https://api.openai.com/auth"].(map[string]any); ok {
		if id, ok := auth["chatgpt_account_id"].(string); ok && id != "" {
			t.AccountID = id
		}
		for _, key := range []string{"chatgpt_plan_type", "plan_type"} {
			if plan, ok := auth[key].(string); ok && plan != "" {
				t.Plan = plan
				break
			}
		}
	}
}

// save writes the whole token file with owner-only permissions.
func (s *Store) save() error {
	data, err := json.MarshalIndent(s.tokens, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("chatgptauth: mkdir: %w", err)
	}
	if err := os.WriteFile(s.path, data, 0o600); err != nil {
		return fmt.Errorf("chatgptauth: write %s: %w", s.path, err)
	}
	// WriteFile keeps the permissions of an existing file; enforce them.
	return os.Chmod(s.path, 0o600)
}

// LoginOptions customises the browser sign-in; the zero value signs in
// against the defaults with the system browser.
type LoginOptions struct {
	// OpenURL opens the authorize URL; nil opens the system browser.
	OpenURL func(string) error
	// HTTP overrides the client of the token exchange.
	HTTP *http.Client
}

// Login runs the authorization-code + PKCE sign-in: it listens on the local
// callback port, opens the browser, waits for the code, exchanges it for the
// tokens, and stores them. The context cancels the wait.
func (s *Store) Login(ctx context.Context, opts LoginOptions) (Tokens, error) {
	verifier, err := pkceVerifier()
	if err != nil {
		return Tokens{}, err
	}
	state, err := randomHex(16)
	if err != nil {
		return Tokens{}, err
	}
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprint(s.port)))
	if err != nil {
		return Tokens{}, fmt.Errorf("chatgptauth: порт %d занят: %w", s.port, err)
	}
	redirect := fmt.Sprintf("http://127.0.0.1:%d/auth/callback", listener.Addr().(*net.TCPAddr).Port)
	codes := make(chan string, 1)
	failures := make(chan error, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/auth/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case q.Get("state") != state:
			http.Error(w, "state не совпал", http.StatusBadRequest)
			select {
			case failures <- errors.New("chatgptauth: state не совпал"):
			default:
			}
		case q.Get("error") != "":
			http.Error(w, "вход отменён", http.StatusBadRequest)
			select {
			case failures <- fmt.Errorf("chatgptauth: вход отменён: %s", q.Get("error")):
			default:
			}
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, "<!doctype html><meta charset='utf-8'><p>Вход выполнен — можно закрыть вкладку и вернуться в Agentum.</p>")
			select {
			case codes <- q.Get("code"):
			default:
			}
		}
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = server.Close()
		case <-done:
		}
	}()
	go func() { _ = server.Serve(listener) }()

	waitCtx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()

	authorize := strings.TrimRight(s.issuer, "/") + "/oauth/authorize?" + url.Values{
		"client_id":                  {s.clientID},
		"redirect_uri":               {redirect},
		"response_type":              {"code"},
		"code_challenge":             {pkceChallenge(verifier)},
		"code_challenge_method":      {"S256"},
		"scope":                      {defaultScopes},
		"state":                      {state},
		"id_token_add_organizations": {"true"},
	}.Encode()
	open := opts.OpenURL
	if open == nil {
		open = OpenBrowser
	}
	if err := open(authorize); err != nil {
		return Tokens{}, fmt.Errorf("chatgptauth: браузер не открылся: %w", err)
	}

	var code string
	select {
	case code = <-codes:
	case err := <-failures:
		return Tokens{}, err
	case <-waitCtx.Done():
		if ctx.Err() != nil {
			return Tokens{}, ctx.Err()
		}
		return Tokens{}, errors.New("chatgptauth: вход не завершён за отведённое время")
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("code_verifier", verifier)
	form.Set("client_id", s.clientID)
	form.Set("redirect_uri", redirect)
	httpClient := s.http
	if opts.HTTP != nil {
		httpClient = opts.HTTP
	}
	t, err := s.tokenRequest(waitCtx, form, Tokens{}, httpClient)
	if err != nil {
		return Tokens{}, err
	}
	if err := s.Set(t); err != nil {
		return Tokens{}, err
	}
	return t, nil
}

// pkceVerifier returns a fresh random code verifier.
func pkceVerifier() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("chatgptauth: random: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// pkceChallenge derives the S256 challenge of a verifier.
func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// randomHex returns n random bytes in hex.
func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("chatgptauth: random: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// firstLine trims an error body to its first line for the message.
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// OpenBrowser opens a URL with the system browser.
func OpenBrowser(target string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	return cmd.Start()
}
