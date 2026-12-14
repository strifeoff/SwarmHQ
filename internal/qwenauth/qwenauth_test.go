package qwenauth

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestLoadMissingAndPersist(t *testing.T) {
	// Isolate the CLI fallback: a real ~/.qwen login must not leak into the
	// test of an empty run.
	t.Setenv("QWEN_HOME", filepath.Join(t.TempDir(), "absent"))
	dir := t.TempDir()
	s, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Tokens(); ok {
		t.Error("empty store claims a sign-in")
	}
	if err := s.Set(Tokens{AccessToken: "acc-1", RefreshToken: "ref-1", ResourceURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(dir, FileName)); err != nil || info.Mode().Perm()&0600 != 0600 || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
		t.Errorf("file mode = %v", info)
	}
	var onDisk Tokens
	if err := json.Unmarshal(data, &onDisk); err != nil || onDisk.AccessToken != "acc-1" {
		t.Errorf("on disk = %s, err = %v", data, err)
	}
	again, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if again.Source() != SourceAgentum {
		t.Errorf("source = %q", again.Source())
	}
}

func TestQwenCLIFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("QWEN_HOME", home)
	qwenDir := t.TempDir()
	// The CLI keeps its tokens nested under "tokens", with a millisecond
	// "expiresAt" and its own baseUrl and clientId at the top.
	creds := fmt.Sprintf(`{"baseUrl":"%s","clientId":"qwen-code-cli","tokens":{"access_token":"cli-acc","refresh_token":"cli-ref","scope":"model:invoke profile:read","expiresAt":%d}}`,
		DefaultIssuer, time.Now().Add(2*time.Hour).UnixMilli())
	if err := os.WriteFile(filepath.Join(home, qwenCredsRel), []byte(creds), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(qwenDir)
	if err != nil {
		t.Fatal(err)
	}
	tokens, ok := s.Tokens()
	if !ok || tokens.AccessToken != "cli-acc" || tokens.RefreshToken != "cli-ref" {
		t.Fatalf("tokens = %+v, ok = %v", tokens, ok)
	}
	if s.issuer != DefaultIssuer || s.clientID != "qwen-code-cli" {
		t.Errorf("issuer/client from the file = %q/%q", s.issuer, s.clientID)
	}
	if s.Source() != SourceQwenCLI {
		t.Errorf("source = %q", s.Source())
	}
	if err := s.Logout(); err != nil {
		t.Fatal(err)
	}
	// The CLI login stays on disk; the run just stopped reading it.
	if _, err := os.Stat(filepath.Join(home, qwenCredsRel)); err != nil {
		t.Errorf("the CLI credential file must survive the logout: %v", err)
	}
	if _, ok := s.Tokens(); ok {
		t.Error("logout left a sign-in")
	}
}

func TestValidTokenRefreshes(t *testing.T) {
	var grant string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		grant = r.FormValue("grant_type")
		fmt.Fprint(w, `{"access_token":"acc-2","expires_in":3600,"resource_url":"https://dashscope.aliyuncs.com/compatible-mode/v1"}`)
	}))
	defer srv.Close()
	s := newTestStore(t)
	s.issuer = srv.URL
	s.http = srv.Client()
	// Expired within the margin, so ValidToken must refresh.
	s.tokens = Tokens{AccessToken: "acc-1", RefreshToken: "ref-1", ExpiresAt: time.Now().Add(10 * time.Second)}
	tokens, err := s.ValidToken(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if tokens.AccessToken != "acc-2" || tokens.RefreshToken != "ref-1" {
		t.Errorf("tokens = %+v", tokens)
	}
	if grant != "refresh_token" {
		t.Errorf("grant = %q", grant)
	}
}

func TestLoginDeviceFlow(t *testing.T) {
	var deviceForm, pollForm string
	var polls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/oauth/device/code":
			deviceForm = r.FormValue("client_id")
			fmt.Fprint(w, `{"device_code":"dev-1","user_code":"USER-1","verification_uri":"https://chat.qwen.ai/activate","verification_uri_complete":"https://chat.qwen.ai/activate?code=USER-1"}`)
		case "/api/oauth/token":
			pollForm = r.FormValue("device_code")
			polls++
			if polls < 3 {
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"error":"authorization_pending"}`)
				return
			}
			fmt.Fprint(w, `{"access_token":"acc-9","refresh_token":"ref-9","resource_url":"https://dashscope.aliyuncs.com/compatible-mode/v1","expires_in":3600}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	opened := make(chan string, 1)
	s := newTestStore(t)
	s.issuer = srv.URL
	s.http = srv.Client()
	tokens, err := s.Login(context.Background(), LoginOptions{
		OpenURL:      func(u string) error { opened <- u; return nil },
		PollInterval: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if tokens.AccessToken != "acc-9" || tokens.RefreshToken != "ref-9" {
		t.Errorf("tokens = %+v", tokens)
	}
	if deviceForm != DefaultClientID {
		t.Errorf("device client_id = %q", deviceForm)
	}
	if pollForm != "dev-1" {
		t.Errorf("poll device_code = %q", pollForm)
	}
	if got := <-opened; got != "https://chat.qwen.ai/activate?code=USER-1" {
		t.Errorf("opened = %q", got)
	}
	if code, _ := s.LoginInfo(); code != "" {
		t.Errorf("LoginInfo must be clear after the login: %q", code)
	}
	if _, ok := s.Tokens(); !ok {
		t.Error("the login did not store the tokens")
	}
}

func TestLoginDenied(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/oauth/device/code" {
			fmt.Fprint(w, `{"device_code":"dev-1","verification_uri":"https://chat.qwen.ai/activate"}`)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":"access_denied","error_description":"user refused"}`)
	}))
	defer srv.Close()
	s := newTestStore(t)
	s.issuer = srv.URL
	s.http = srv.Client()
	_, err := s.Login(context.Background(), LoginOptions{OpenURL: func(string) error { return nil }, PollInterval: time.Millisecond})
	if err == nil || !contains(err.Error(), "user refused") {
		t.Fatalf("err = %v", err)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 || indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
