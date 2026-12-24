package chatgptauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeJWT builds an unsigned JWT whose payload carries the claims of the
// test; the signature part is a placeholder, because the client never
// verifies it.
func fakeJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	return "header." + base64.RawURLEncoding.EncodeToString(payload) + ".sig"
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

func TestPKCEChallenge(t *testing.T) {
	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	sum := sha256.Sum256([]byte(verifier))
	want := base64.RawURLEncoding.EncodeToString(sum[:])
	if got := pkceChallenge(verifier); got != want {
		t.Errorf("challenge = %q, want %q", got, want)
	}
}

func TestApplyClaims(t *testing.T) {
	exp := time.Now().Add(time.Hour).Unix()
	tk := Tokens{IDToken: fakeJWT(t, map[string]any{
		"email": "user@example.com",
		"exp":   float64(exp),
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_account_id": "acct-42",
			"chatgpt_plan_type":  "plus",
		},
	})}
	applyClaims(&tk)
	if tk.AccountID != "acct-42" || tk.Plan != "plus" || tk.Email != "user@example.com" {
		t.Errorf("claims = %+v", tk)
	}
	if !tk.ExpiresAt.Equal(time.Unix(exp, 0)) {
		t.Errorf("ExpiresAt = %v, want %v", tk.ExpiresAt, time.Unix(exp, 0))
	}
}

func TestStoreSetLoadAndPermissions(t *testing.T) {
	dir := t.TempDir()
	s, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	tk := Tokens{AccessToken: "a", RefreshToken: "r", AccountID: "acct"}
	if err := s.Set(tk); err != nil {
		t.Fatal(err)
	}
	fresh, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := fresh.Tokens()
	if !ok || got.AccessToken != "a" || got.RefreshToken != "r" {
		t.Fatalf("tokens = %+v, ok = %v", got, ok)
	}
	if fresh.Source() != SourceAgentum {
		t.Errorf("source = %q", fresh.Source())
	}
	info, err := os.Stat(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	// Windows exposes the read-only attribute through FileMode, not POSIX group/other bits.
	if perm := info.Mode().Perm(); perm&0600 != 0600 || (runtime.GOOS != "windows" && perm != 0600) {
		t.Errorf("file mode = %o, want 600", perm)
	}
}

func TestCodexFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	codexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{
		"auth_mode": "chatgpt",
		"tokens": map[string]any{
			"access_token":  "codex-access",
			"refresh_token": "codex-refresh",
			"account_id":    "codex-acct",
			"id_token":      fakeJWT(t, map[string]any{"email": "c@example.com"}),
		},
	}
	data, _ := json.Marshal(doc)
	if err := os.WriteFile(filepath.Join(codexDir, "auth.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	got, ok := s.Tokens()
	if !ok || got.AccessToken != "codex-access" || got.AccountID != "codex-acct" {
		t.Fatalf("tokens = %+v, ok = %v", got, ok)
	}
	if s.Source() != SourceCodex {
		t.Errorf("source = %q, want codex-cli", s.Source())
	}
	// Logout forgets the run's own file and leaves the Codex login alone.
	if err := s.Logout(); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Tokens(); ok {
		t.Error("tokens still present after logout")
	}
	if _, err := os.Stat(filepath.Join(codexDir, "auth.json")); err != nil {
		t.Errorf("codex login was touched: %v", err)
	}
}

func TestValidTokenRefreshes(t *testing.T) {
	var got url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oauth/token" {
			http.Error(w, "path", http.StatusNotFound)
			return
		}
		_ = r.ParseForm()
		got = r.PostForm
		fmt.Fprint(w, `{"access_token":"new-access","expires_in":3600,"id_token":"`+fakeJWT(t, map[string]any{})+`"}`)
	}))
	defer srv.Close()
	dir := t.TempDir()
	s := &Store{path: filepath.Join(dir, FileName), issuer: srv.URL, clientID: DefaultClientID, port: freePort(t)}
	s.tokens = Tokens{AccessToken: "old", RefreshToken: "ref", ExpiresAt: time.Now().Add(-time.Minute)}
	tk, err := s.ValidToken(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if tk.AccessToken != "new-access" {
		t.Errorf("access = %q", tk.AccessToken)
	}
	if got.Get("grant_type") != "refresh_token" || got.Get("refresh_token") != "ref" {
		t.Errorf("form = %v", got)
	}
	// The refreshed token persists: a fresh store reads it back.
	fresh, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if back, ok := fresh.Tokens(); !ok || back.AccessToken != "new-access" {
		t.Errorf("persisted = %+v", back)
	}
}

func TestValidTokenNotLoggedIn(t *testing.T) {
	// Isolate the home so the Codex CLI fallback finds nothing either.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	s, err := Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ValidToken(context.Background()); !errors.Is(err, ErrNotLoggedIn) {
		t.Errorf("err = %v, want ErrNotLoggedIn", err)
	}
}

func TestLoginFlow(t *testing.T) {
	var exchanged url.Values
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		exchanged = r.PostForm
		fmt.Fprint(w, `{"access_token":"login-access","refresh_token":"login-refresh","expires_in":3600,"id_token":"`+fakeJWT(t, map[string]any{
			"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": "acct-7", "chatgpt_plan_type": "plus"},
		})+`"}`)
	}))
	defer tokenSrv.Close()
	dir := t.TempDir()
	s := &Store{path: filepath.Join(dir, FileName), issuer: tokenSrv.URL, clientID: DefaultClientID, port: freePort(t)}
	// The fake browser: it reads the authorize URL and completes the
	// callback the way the issuer would.
	open := func(target string) error {
		u, err := url.Parse(target)
		if err != nil {
			return err
		}
		q := u.Query()
		if q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" {
			return fmt.Errorf("authorize URL = %s", target)
		}
		callback := q.Get("redirect_uri") + "?code=test-code&state=" + url.QueryEscape(q.Get("state"))
		resp, err := http.Get(callback)
		if err != nil {
			return err
		}
		resp.Body.Close()
		return nil
	}
	tk, err := s.Login(context.Background(), LoginOptions{OpenURL: open})
	if err != nil {
		t.Fatal(err)
	}
	if tk.AccessToken != "login-access" || tk.AccountID != "acct-7" || tk.Plan != "plus" {
		t.Errorf("tokens = %+v", tk)
	}
	if exchanged.Get("grant_type") != "authorization_code" || exchanged.Get("code") != "test-code" {
		t.Errorf("exchange form = %v", exchanged)
	}
	if exchanged.Get("code_verifier") == "" {
		t.Error("no code_verifier in the exchange")
	}
	if s.Source() != SourceAgentum {
		t.Errorf("source = %q", s.Source())
	}
}

func TestLoginRejectsForeignState(t *testing.T) {
	dir := t.TempDir()
	s := &Store{path: filepath.Join(dir, FileName), issuer: "http://127.0.0.1:1", clientID: DefaultClientID, port: freePort(t)}
	open := func(target string) error {
		u, _ := url.Parse(target)
		q := u.Query()
		callback := q.Get("redirect_uri") + "?code=x&state=wrong"
		resp, err := http.Get(callback)
		if err != nil {
			return err
		}
		resp.Body.Close()
		return nil
	}
	if _, err := s.Login(context.Background(), LoginOptions{OpenURL: open}); err == nil || !strings.Contains(err.Error(), "state") {
		t.Errorf("err = %v, want a state refusal", err)
	}
}
