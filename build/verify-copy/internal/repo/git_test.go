package repo

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func project(t *testing.T) (context.Context, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git unavailable")
	}
	parent := t.TempDir()
	t.Setenv("HOME", parent)
	t.Setenv("USERPROFILE", parent)
	dir := filepath.Join(parent, "Проект")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := Apply(ctx, dir, State{}, Request{Action: "init"}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"user.name", "Test"}, {"user.email", "local@example.invalid"}, {"commit.gpgsign", "false"}, {"core.hooksPath", filepath.Join(parent, "empty")}} {
		if _, err := git(ctx, dir, "config", args[0], args[1]); err != nil {
			t.Fatal(err)
		}
	}
	return ctx, dir
}

func TestProjectLifecycle(t *testing.T) {
	ctx, dir := project(t)
	state := func() State {
		t.Helper()
		s, e := Status(ctx, dir)
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	apply := func(r Request) {
		t.Helper()
		s := state()
		r.Version = s.Version
		if e := Apply(ctx, dir, s, r); e != nil {
			t.Fatal(r.Action, e)
		}
	}
	save := func(name, b string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(b), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const f = "пример [1].txt"
	save(f, "line one\n")
	save("пример 1.txt", "untouched")
	save(".env", "do not expose")
	s := state()
	if !s.Ready || s.Branch != "main" || s.Head != "" || len(s.Files) != 3 {
		t.Fatal(s)
	}
	for _, bad := range []string{"../bad", ".env", ":(glob)*"} {
		if _, err := Diff(ctx, dir, s, Request{Path: bad}); err == nil {
			t.Error("allowed diff", bad)
		}
		if Apply(ctx, dir, s, Request{Action: "stage", Version: s.Version, Path: bad}) == nil {
			t.Error("allowed stage", bad)
		}
	}
	if d, e := Diff(ctx, dir, s, Request{Path: f}); e != nil || !strings.Contains(d, "+ line one") {
		t.Fatal(d, e)
	}
	apply(Request{Action: "stage", Path: f})
	apply(Request{Action: "unstage", Path: f})
	apply(Request{Action: "stage", Path: f})
	if Apply(ctx, dir, state(), Request{Action: "commit", Message: "stale", Version: s.Version}) == nil {
		t.Fatal("stale commit accepted")
	}
	apply(Request{Action: "commit", Message: "Проект"})
	if files, e := git(ctx, dir, "ls-files"); e != nil || files != f {
		t.Fatalf("committed %q %v", files, e)
	}
	apply(Request{Action: "create", Branch: "test/new"})
	save(f, "line two\n")
	apply(Request{Action: "stage", Path: f})
	save(f, "line three\n")
	s = state()
	for staged, want := range map[bool]string{true: "+line two", false: "+line three"} {
		if d, e := Diff(ctx, dir, s, Request{Path: f, Staged: staged}); e != nil || !strings.Contains(d, want) {
			t.Fatalf("diff %s %v", d, e)
		}
	}
	save(f, "line four\n")
	apply(Request{Action: "stage", Path: f})
	if state().Version == s.Version {
		t.Fatal("staged blob change did not invalidate version")
	}
	apply(Request{Action: "unstage", Path: f})
	apply(Request{Action: "link", Repo: "team/example"})
	s = state()
	if s.GitHub != "team/example" || s.Branch != "test/new" {
		t.Fatal(s)
	}
	if Apply(ctx, dir, s, Request{Action: "switch", Branch: "main", Version: s.Version}) == nil {
		t.Fatal("dirty switch accepted")
	}
	copyDir, e := Copy(ctx, dir, filepath.Dir(dir), s, Request{Action: "worktree", Version: s.Version, Branch: "test/review"})
	if e != nil {
		t.Fatal(e)
	}
	wt, e := Status(ctx, copyDir)
	if e != nil || wt.Head != s.Head || wt.Branch != "test/review" || len(wt.Files) != 0 {
		t.Fatal(e, wt)
	}
	if _, e = git(ctx, dir, "remote", "set-url", "--push", "origin", "https://github.com/elsewhere/other.git"); e != nil {
		t.Fatal(e)
	}
	if s = state(); s.GitHub != "" || Apply(ctx, dir, s, Request{Action: "push", Version: s.Version}) == nil {
		t.Fatal("unsafe origin")
	}
}

func TestOriginParsing(t *testing.T) {
	for _, v := range []string{"https://github.com/test/repo.git", "git@github.com:test/repo.git", "ssh://git@github.com/test/repo", "test/repo"} {
		if Slug(v) != "test/repo" {
			t.Errorf("rejected %s", v)
		}
	}
	for _, v := range []string{"https://github.com.local/u/x", "https://key@github.com/u/x", "file:///tmp/x", "--x/y", "owner/..", "u/x?secret=1", "u/a#test", "owner/repo/path"} {
		if Slug(v) != "" {
			t.Errorf("accepted %q", v)
		}
	}
}

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGitHubDraftAndPrivate(t *testing.T) {
	ctx, dir := project(t)
	s, e := Status(ctx, dir)
	if e != nil {
		t.Fatal(e)
	}
	head := "1234"
	posts := 0
	a := api{token: "mock", client: &http.Client{Transport: fakeTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.github.com" || r.URL.Scheme != "https" || r.Header.Get("Authorization") != "Bearer mock" {
			t.Fatal("auth or destination")
		}
		var input map[string]any
		if r.Method == "POST" {
			posts++
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Fatal(err)
			}
		}
		var payload string
		switch r.URL.Path {
		case "/user":
			payload = `{"login":"me"}`
		case "/user/repos":
			if r.Method == "POST" {
				if input["private"] != true || input["name"] != "app" {
					t.Fatal(input)
				}
				payload = `{"full_name":"me/app","private":true}`
			} else {
				payload = `[{"full_name":"me/app"}]`
			}
		case "/repos/me/app":
			payload = `{"full_name":"me/app","default_branch":"main"}`
		case "/repos/me/app/issues":
			payload = `[{"title":"Test","number":3,"pull_request":{}}]`
		case "/repos/me/app/git/ref/heads/test/new":
			payload = `{"object":{"sha":"` + head + `"}}`
		case "/repos/me/app/pulls":
			if input["draft"] != true || input["base"] != "main" || input["head"] != "test/new" {
				t.Fatal(input)
			}
			payload = `{"number":42}`
		default:
			t.Fatalf("unexpected request %s", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}, nil
	})}}
	_, err := a.perform(ctx, dir, s, Request{Action: "private", Repo: "me/app", Version: s.Version})
	if err != nil {
		t.Fatal(err)
	}
	s, err = Status(ctx, dir)
	if err != nil || s.GitHub != "me/app" {
		t.Fatal(s, err)
	}
	d, err := a.perform(ctx, dir, s, Request{Action: "github"})
	if err != nil || len(d.Repos) != 1 || len(d.Items) != 1 || d.Items[0].Pull == nil || d.Current.Default != "main" {
		t.Fatal(d, err)
	}
	s.Branch = "test/new"
	s.Head = head
	q := Request{Action: "draft", Message: "Title", Branch: "main"}
	d, err = a.perform(ctx, dir, s, q)
	if err != nil || d.Number != 42 {
		t.Fatal(d, err)
	}
	head = "9999"
	if _, err = a.perform(ctx, dir, s, q); err == nil || posts != 2 {
		t.Fatal("draft sent for different HEAD")
	}
}
