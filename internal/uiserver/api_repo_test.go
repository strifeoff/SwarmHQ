package uiserver

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"agentum/internal/repo"
)

func TestRepoScope(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	f, dir := projectsFixture(t)
	resp, err := f.http.Client().Get(f.http.URL + "/api/repo")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatal("missing session guard")
	}
	if code, _ := f.post(t, "/api/repo", map[string]string{"action": "init", "dir": dir}); code != 409 {
		t.Fatal("no active project", code)
	}
	f.server.workspace = dir
	f.server.settings = filepath.Join(dir, "settings.json")
	if code, _ := f.post(t, "/api/repo", map[string]string{"action": "init"}); code != 409 {
		t.Fatal("install dir", code)
	}
	f.server.settings = filepath.Join(t.TempDir(), "settings.json")
	if code, body := f.post(t, "/api/repo", map[string]string{"action": "init"}); code != 200 {
		t.Fatal(code, body)
	}
	if err = os.Mkdir(filepath.Join(dir, ".agentum"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, ".agentum", "ui.pid"), []byte("123"), 0600); err != nil {
		t.Fatal(err)
	}
	code, data := f.get(t, "/api/repo")
	var s repo.State
	if code != 200 || json.Unmarshal([]byte(data), &s) != nil || !s.Ready || len(s.Files) != 0 {
		t.Fatal(data)
	}
	if code, _ := f.post(t, "/api/repo", repo.Request{Action: "reset", Version: s.Version}); code != 400 {
		t.Fatal("arbitrary command", code)
	}
	f.server.projects = ""
	if code, _ := f.post(t, "/api/repo", repo.Request{Action: "link", Repo: "me/test", Version: s.Version}); code != 409 {
		t.Fatal("changed a read-only project", code)
	}
}
