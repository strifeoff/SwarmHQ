package automation

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentum/internal/devloop"
)

func reviewLoop() Job {
	j := devFixture()
	j.ID = "job"
	j.Version = 8
	j.Spec.Team = []string{"lead", "coder"}
	j.Team = map[string]Agent{"coder": {ID: "coder"}}
	j.State = "blocked"
	j.Development = &Development{Runs: []Trial{{Task: "@verify-1", Result: devloop.Result{Passed: true, Steps: []devloop.Step{{Name: "Запуск в браузере · dist/index.html", Status: "passed"}}}}}}
	j.Tasks = append(j.Tasks,
		Task{Assignment: Assignment{ID: "@review-1"}, Kind: "review", State: "done", Reason: "review_failed", Result: "old", Attempts: []Attempt{{Agent: "lead"}}},
		Task{Assignment: Assignment{ID: "@fix-1", Prompt: "old"}, Kind: "repair", State: "done"},
		Task{Assignment: Assignment{ID: "@verify-1"}, Kind: "verify", State: "done", Attempts: []Attempt{{ID: "01234567-aaaa-bbbb-cccc-123456789012", End: time.Unix(1, 0)}}},
		Task{Assignment: Assignment{ID: "review", Agent: "lead"}, Kind: "review", State: "failed", Reason: "provider_error", Attempts: []Attempt{{Reason: "provider_error"}}})
	return j
}

func TestResumeOnlyCurrentReview(t *testing.T) {
	j := reviewLoop()
	c := Controller{}
	if err := c.control(&j, Request{Action: "resume", Reviewer: "coder"}); err != nil {
		t.Fatal(err)
	}
	if j.task("@review-1").State != "done" || j.task("review").State != "ready" || j.task("review").Agent != "coder" {
		t.Fatal("archived review requeued")
	}
	if validateAnswer(&j, j.task("@review-1"), `{"accepted":true,"report":"wrong"}`) == nil {
		t.Fatal("old review accepted")
	}
}

func TestRestoreAcceptedReview(t *testing.T) {
	j := reviewLoop()
	j.State = "completed"
	j.Report = "accepted"
	old, final := j.task("@review-1"), j.task("review")
	final.State, final.Reason = "ready", "worker_busy"
	old.RetryFrom, old.Result = 1, j.Report
	j.restoreReviewTimeline()
	if final.State != "ready" {
		t.Fatal("fabricated a successful review")
	}
	old.Attempts = append(old.Attempts, Attempt{Agent: "coder", Start: time.Unix(2, 0), End: time.Unix(3, 0)})
	j.restoreReviewTimeline()
	j.restoreReviewTimeline()
	if final.State != "done" || final.Result != j.Report || final.Reason != "" || final.Agent != "coder" || len(final.Attempts) != 2 || len(old.Attempts) != 1 || old.Result != "old" {
		t.Fatal(old, final)
	}
}

func TestVerifiedWebPreview(t *testing.T) {
	j := reviewLoop()
	dir := t.TempDir()
	trial := &j.Development.Runs[0]
	trial.Directory = filepath.Join(dir, "Agentum-dev-01234567-01")
	if err := os.MkdirAll(filepath.Join(trial.Directory, "dist"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"dist/index.html": "Hello", "dist/app.js": "export default 1", "dist/.env": "private", "package.json": "private"} {
		if err := os.WriteFile(filepath.Join(trial.Directory, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	c := &Controller{root: dir, runtime: devRuntime{}, jobs: map[string]Job{j.ID: j}, ctx: ctx, stop: cancel}
	defer c.Close()
	if _, err := c.Preview(j.ID, j.Version, false); err == nil {
		t.Fatal("allowed blocked build")
	}
	j.State = "completed"
	j.task("review").State = "done"
	c.jobs[j.ID] = j
	if _, err := c.Preview(j.ID, j.Version-1, false); err == nil {
		t.Fatal("stale revision")
	}
	url, err := c.Preview(j.ID, j.Version, false)
	if err != nil || !strings.HasPrefix(url, "http://127.0.0.1:") {
		t.Fatal(url, err)
	}
	if second, err := c.Preview(j.ID, j.Version, false); err != nil || second != url {
		t.Fatal("duplicate server")
	}
	for path, code := range map[string]int{"": 200, "app.js": 200, ".env": 404, "../package.json": 404, "package.json": 404, "api/v1/automation": 404, "badhost": 404, "..%5cpackage.json": 404} {
		req, _ := http.NewRequest("GET", url+path, nil)
		if path == "badhost" {
			req.Host = "foreign.test"
			req.URL.Path = "/"
		}
		res, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != code || path == "" && string(b) != "Hello" || path == "app.js" && !strings.Contains(res.Header.Get("Content-Type"), "javascript") {
			t.Fatal(path, res.StatusCode)
		}
	}
	if _, err := c.Preview(j.ID, j.Version, true); err != nil {
		t.Fatal(err)
	}
	if res, err := http.Get(url); err == nil {
		res.Body.Close()
		t.Fatal("server still running")
	}
}
