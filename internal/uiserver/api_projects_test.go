package uiserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// projectsFixture is a fixture in the chat mode with a project file in a temp
// directory and the plain chat active.
func projectsFixture(t *testing.T) (*fixture, string) {
	t.Helper()
	dir := t.TempDir()
	f := newFixture(t, nil, nil)
	f.server.workspace = ""
	f.server.projects = filepath.Join(dir, "projects.json")
	return f, dir
}

// TestProjectsGetEmpty checks that a fresh chat reports the plain chat active
// and no granted folders, and that the file is seeded on the first read.
func TestProjectsGetEmpty(t *testing.T) {
	f, dir := projectsFixture(t)
	status, body := f.get(t, "/api/projects")
	if status != 200 {
		t.Fatalf("GET status = %d: %s", status, body)
	}
	var got projectsResponse
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got.Current != "" || len(got.Projects) != 0 || got.ReadOnly {
		t.Errorf("fresh chat = %+v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "projects.json")); err != nil {
		t.Errorf("the first read did not seed the file: %v", err)
	}
}

func TestForgetProject(t *testing.T) {
	f, dir := projectsFixture(t)
	for _, active := range []bool{false, true} {
		folder := filepath.Join(dir, "тест")
		if err := os.MkdirAll(folder, 0700); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(folder, "keep.txt")
		if err := os.WriteFile(file, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		q := map[string]string{"path": folder}
		if code, _ := f.post(t, "/api/projects", q); code != 200 {
			t.Fatal(code)
		}
		if active {
			if code, _ := f.post(t, "/api/projects/select", q); code != 200 {
				t.Fatal(code)
			}
		}
		if code, _ := f.post(t, "/api/projects/remove", q); code != 200 {
			t.Fatal(code)
		}
		if data, err := os.ReadFile(file); err != nil || string(data) != "keep" {
			t.Fatal("project files changed")
		}
		if code, _ := f.post(t, "/api/projects/remove", q); code != 404 {
			t.Fatal(code)
		}
		_, raw := f.get(t, "/api/projects")
		var got projectsResponse
		if json.Unmarshal([]byte(raw), &got) != nil || got.Current != "" || len(got.Projects) != 0 {
			t.Fatal(raw)
		}
	}
}

// TestProjectsAddAndSelect grants a folder, checks it lands in the list and
// the file, and that selecting it restarts the run in that folder.
func TestProjectsAddAndSelect(t *testing.T) {
	f, dir := projectsFixture(t)
	proj := filepath.Join(dir, "proj1")
	if err := os.Mkdir(proj, 0o755); err != nil {
		t.Fatal(err)
	}

	// Adding the folder puts it in the list but keeps the plain chat active.
	status, body := f.post(t, "/api/projects", map[string]string{"path": proj})
	if status != 200 {
		t.Fatalf("add status = %d: %s", status, body)
	}
	var added struct {
		Current  string        `json:"current"`
		Projects []projectView `json:"projects"`
	}
	if err := json.Unmarshal([]byte(body), &added); err != nil {
		t.Fatal(err)
	}
	if added.Current != "" || len(added.Projects) != 1 || added.Projects[0].Path != proj {
		t.Errorf("after add = %+v", added)
	}
	if added.Projects[0].Name != "proj1" {
		t.Errorf("project name = %q, want proj1", added.Projects[0].Name)
	}

	// The file carries the folder.
	data, err := os.ReadFile(filepath.Join(dir, "projects.json"))
	if err != nil || !strings.Contains(string(data), "proj1") {
		t.Errorf("the file misses the folder: %q, %v", data, err)
	}

	// Selecting it restarts the run; the journal records the switch.
	old := restartDelay
	restartDelay = time.Millisecond
	t.Cleanup(func() { restartDelay = old })
	done := make(chan string, 1)
	f.server.restart = func(contour string) { done <- contour }
	f.server.contour = "dev"

	status, _ = f.post(t, "/api/projects/select", map[string]string{"path": proj})
	if status != 200 {
		t.Fatalf("select status = %d", status)
	}
	select {
	case got := <-done:
		if got != "dev" {
			t.Errorf("restart hook got %q, want dev", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the restart never fired")
	}
	found := false
	for _, ev := range f.journal.Snapshot() {
		if ev.Kind == "project_switch" && ev.Payload["project"] == proj {
			found = true
		}
	}
	if !found {
		t.Error("the journal misses the project_switch event")
	}
}

// TestProjectsAddRefusesMissing checks that a folder that is not there is
// refused before anything is written.
func TestProjectsAddRefusesMissing(t *testing.T) {
	f, dir := projectsFixture(t)
	missing := filepath.Join(dir, "nope")
	if status, _ := f.post(t, "/api/projects", map[string]string{"path": missing}); status != 400 {
		t.Errorf("missing folder: status = %d, want 400", status)
	}
	if status, _ := f.post(t, "/api/projects", map[string]string{"path": ""}); status != 400 {
		t.Errorf("empty path: status = %d, want 400", status)
	}
}

// TestProjectsReadOnly checks the project mode: the list is read-only and the
// mutations are refused.
func TestProjectsReadOnly(t *testing.T) {
	f := newFixture(t, nil, nil)
	f.server.projects = "" // project mode: the specification owns the workspace
	f.server.workspace = "/spec/ws"

	status, body := f.get(t, "/api/projects")
	if status != 200 {
		t.Fatalf("GET status = %d: %s", status, body)
	}
	var got projectsResponse
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if !got.ReadOnly || got.Current != "/spec/ws" {
		t.Errorf("project mode = %+v", got)
	}
	if status, _ := f.post(t, "/api/projects", map[string]string{"path": "/tmp"}); status != 409 {
		t.Errorf("add in project mode: status = %d, want 409", status)
	}
	if status, _ := f.post(t, "/api/projects/select", map[string]string{"path": ""}); status != 409 {
		t.Errorf("select in project mode: status = %d, want 409", status)
	}
}

// TestProjectsGuarded checks the new endpoints sit behind the session token.
func TestProjectsGuarded(t *testing.T) {
	f := newFixture(t, nil, nil)
	resp, err := f.http.Client().Get(f.http.URL + "/api/projects")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status without a token = %d, want 401", resp.StatusCode)
	}
}

// TestPickFolderReturnsPath checks that the chooser's answer comes back as the
// chosen path.
func TestPickFolderReturnsPath(t *testing.T) {
	f := newFixture(t, nil, nil)
	f.server.pickFunc = func() (string, error) { return "/Users/you/demo", nil }
	status, body := f.post(t, "/api/pick-folder", map[string]string{})
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	var got struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got.Path != "/Users/you/demo" {
		t.Errorf("path = %q", got.Path)
	}
}

// TestPickFolderCancelled checks that a cancelled chooser is reported as an
// empty path and no error, so the form stays as it was.
func TestPickFolderCancelled(t *testing.T) {
	f := newFixture(t, nil, nil)
	f.server.pickFunc = func() (string, error) { return "", nil }
	status, body := f.post(t, "/api/pick-folder", map[string]string{})
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	if !strings.Contains(body, `"path":""`) {
		t.Errorf("body = %s, want an empty path", body)
	}
}

// TestPickFolderError checks that a chooser failure is reported as an error.
func TestPickFolderError(t *testing.T) {
	f := newFixture(t, nil, nil)
	f.server.pickFunc = func() (string, error) { return "", errors.New("осascript упал") }
	if status, _ := f.post(t, "/api/pick-folder", map[string]string{}); status != 400 {
		t.Errorf("status = %d, want 400", status)
	}
}

// TestPickFolderUnavailable checks that without a chooser the endpoint reports
// that it is unavailable.
func TestPickFolderUnavailable(t *testing.T) {
	f := newFixture(t, nil, nil)
	f.server.pickFunc = nil
	if status, _ := f.post(t, "/api/pick-folder", map[string]string{}); status != 409 {
		t.Errorf("status = %d, want 409", status)
	}
}
