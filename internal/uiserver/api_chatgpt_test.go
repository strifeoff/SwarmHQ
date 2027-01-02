package uiserver

// This file tests the ChatGPT sign-in endpoints: the status view over the
// stored tokens, the logout that forgets them, and the refusal when the run
// has no token store at all.

import (
	"encoding/json"
	"testing"
	"time"

	"agentum/internal/chatgptauth"
)

// TestChatGPTStatusAndLogout checks that the status reports the stored
// sign-in and the logout clears it.
func TestChatGPTStatusAndLogout(t *testing.T) {
	// os.UserHomeDir uses USERPROFILE on Windows. Do not discover a real
	// Codex CLI session while exercising the empty-store and logout paths.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	store, err := chatgptauth.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t, nil, nil)
	f.server.chatgptAuth = store

	status, body := f.get(t, "/api/chatgpt/status")
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	var view chatgptView
	if err := json.Unmarshal([]byte(body), &view); err != nil {
		t.Fatal(err)
	}
	if view.LoggedIn {
		t.Error("empty store reported a sign-in")
	}

	if err := store.Set(chatgptauth.Tokens{
		AccessToken: "a",
		AccountID:   "acct-3",
		Plan:        "plus",
		Email:       "u@example.com",
		ExpiresAt:   time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	_, body = f.get(t, "/api/chatgpt/status")
	if err := json.Unmarshal([]byte(body), &view); err != nil {
		t.Fatal(err)
	}
	if !view.LoggedIn || view.Account != "acct-3" || view.Plan != "plus" || view.Email != "u@example.com" {
		t.Errorf("view = %+v", view)
	}

	status, _ = f.post(t, "/api/chatgpt/logout", map[string]any{})
	if status != 200 {
		t.Fatalf("logout status = %d", status)
	}
	_, body = f.get(t, "/api/chatgpt/status")
	if err := json.Unmarshal([]byte(body), &view); err != nil {
		t.Fatal(err)
	}
	if view.LoggedIn {
		t.Errorf("sign-in survived the logout: %+v", view)
	}
}

// TestChatGPTWithoutStore checks that every endpoint refuses when the run
// has no token store.
func TestChatGPTWithoutStore(t *testing.T) {
	f := newFixture(t, nil, nil)
	for _, path := range []string{"/api/chatgpt/status", "/api/chatgpt/login", "/api/chatgpt/logout", "/api/chatgpt/models"} {
		var status int
		if path == "/api/chatgpt/status" {
			status, _ = f.get(t, path)
		} else {
			status, _ = f.post(t, path, map[string]any{})
		}
		if status != 409 {
			t.Errorf("%s: status = %d, want 409", path, status)
		}
	}
}

// TestQwenWithoutStore checks that every Qwen endpoint refuses when the run
// has no token store, the same guard as the ChatGPT ones.
func TestQwenWithoutStore(t *testing.T) {
	f := newFixture(t, nil, nil)
	for _, path := range []string{"/api/qwen/status", "/api/qwen/login", "/api/qwen/logout", "/api/qwen/models"} {
		var status int
		if path == "/api/qwen/status" {
			status, _ = f.get(t, path)
		} else {
			status, _ = f.post(t, path, map[string]any{})
		}
		if status != 409 {
			t.Errorf("%s: status = %d, want 409", path, status)
		}
	}
}
