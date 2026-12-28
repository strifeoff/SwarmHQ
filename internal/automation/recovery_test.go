package automation

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"agentum/internal/foundation"
)

func TestStrictRecovery(t *testing.T) {
	for _, prior := range []string{`{"accepted":false,"report":"bad","extra":1}`, `{"accepted":false,"accepted":true}`, "incomplete"} {
		task := Task{Kind: "review", Attempts: []Attempt{{Rejected: prior}, {FormatOnly: true}}}
		if validateAnswer(&Job{}, &task, `{"accepted":true,"report":"ok"}`) == nil {
			t.Fatal("format changed verdict")
		}
	}
	if !(Task{Attempts: []Attempt{{Rejected: `{"accepted":true,"report":"OK","extra":1}`}, {FormatOnly: true}}}).mayAccept() {
		t.Fatal("explicit approval was lost")
	}
	good := `{"report":"brace } in text","accepted":false}`
	for _, answer := range []string{good, "Итог:\n```json\n" + good + "\n```\nконец", "  " + good + "  "} {
		j := Job{Spec: Spec{Mode: Developer}}
		if err := validateAnswer(&j, &Task{Kind: "review"}, answer); err != nil || j.State != "needs_revision" {
			t.Fatal(answer, err)
		}
	}
	for _, answer := range []string{good + good, "[" + good + "]", `{"accepted":true,"report":"x","extra":3}`, `{"accepted":false,"accepted":true,"report":"x"}`, `{"report":"x"}`, `{"accepted":true,"report":"  "}`, `{"wrapper":` + good + "}"} {
		if err := validateAnswer(&Job{}, &Task{Kind: "review"}, answer); err == nil {
			t.Fatal(answer)
		}
	}
}

func TestNodeProjectPlan(t *testing.T) {
	files := []string{"package.json", "scripts/build.mjs", "scripts/serve.cjs", "tests/engine.test.cjs", "tests/browser.spec.cjs", "playwright.config.cjs", "README.md", ".gitignore"}
	a := Assignment{ID: "tests-tooling", Agent: "chat-3", Prompt: "test", Criteria: "build", Files: files, Depends: []string{}}
	j := Job{Spec: Spec{Mode: Developer, Team: []string{a.Agent}}, Team: map[string]Agent{a.Agent: {ID: a.Agent}}}
	p := Plan{Summary: "test", Tasks: []Assignment{a}}
	old := j
	old.State = "paused"
	old.Tasks = []Task{{Kind: "plan", State: "interrupted", Attempts: []Attempt{{Reason: "invalid_output", Rejected: payload(p)}, {Reason: "interrupted"}}}}
	if err := (&Controller{}).control(&old, Request{Action: "resume"}); err != nil || old.State != "waiting_plan" || len(old.Tasks) != 2 || old.Tasks[0].State != "done" {
		t.Fatal("could not restore previously rejected plan", err)
	}
	task := Task{Kind: "plan", Assignment: Assignment{Agent: a.Agent}}
	if err := validateAnswer(&j, &task, payload(p)); err != nil {
		t.Fatal(err)
	}
	if len(j.Tasks) != 1 || j.State != "waiting_plan" {
		t.Fatal(j.State)
	}
	for _, name := range files {
		if err := verifyFile(name, "{}"); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".env", ".git/config", ".github/workflows/ci.yml", "../escape.cjs", "node_modules/demo.mjs", ".gitignore/escape.js", "src/.gitignore"} {
		if safeName(name) {
			t.Fatal(name)
		}
	}
	p.Tasks[0].Files = []string{"dist/app.js"}
	raw := payload(p)
	err := validateAnswer(&j, &task, raw)
	if err == nil {
		t.Fatal("unsafe plan")
	}
	task.Attempts = []Attempt{{Agent: a.Agent, Reason: "invalid_output"}}
	task.reject(raw, err)
	if !task.pendingFormat() || !strings.Contains(task.Attempts[0].Diagnostic, "dist/app.js") {
		t.Fatal(task.Attempts)
	}
	task.Attempts = append(task.Attempts, Attempt{Agent: a.Agent, Reason: "invalid_output", FormatOnly: true})
	task.reject(raw, err)
	if task.pendingFormat() {
		t.Fatal("repeated correction")
	}
}

func TestReviewFormatting(t *testing.T) {
	var calls atomic.Int32
	f := setup(t, simulation{func(ctx context.Context, in Call) (string, error) {
		switch calls.Add(1) {
		case 1:
			return payload(Plan{Summary: "plan", Tasks: []Assignment{{ID: "worker", Agent: in.Agent.ID, Prompt: "work", Criteria: "ok", Depends: []string{}}}}), nil
		case 2:
			return payload(Output{Result: "done", Changes: []Change{{"index.html", "<h1>PRIVATE FILE</h1>"}}}), nil
		case 3:
			if !strings.Contains(in.Prompt, "PRIVATE FILE") {
				t.Error("missing original")
			}
			return `{"accepted":false,"report":"broken","typo":1}`, nil
		case 4:
			if !strings.Contains(in.Prompt, "broken") || strings.Contains(in.Prompt, "PRIVATE FILE") || len(in.MCP) > 0 || len(in.History) > 0 || in.Agent.Instructions != "" {
				t.Error("not isolated")
			}
			return `{"accepted":false,"report":"broken"}`, nil
		}
		return "", denied
	}})
	aid := f.agent("main")
	spec := seed(Developer, aid)
	spec.Pipeline = "initial"
	id := f.cmd(Request{Action: "start", Spec: spec})
	j := f.wait(id, "waiting_plan")
	f.cmd(Request{Action: "approve", ID: id, Version: j.Version})
	j = f.wait(id, "needs_revision")
	a := j.task("review").Attempts
	if len(a) != 2 || !a[1].FormatOnly || a[0].Diagnostic == "" || !strings.Contains(a[0].Rejected, "typo") {
		t.Fatal(a)
	}
	f.close()
	f.open()
	restored, _ := f.Get(id)
	if restored.task("review").Attempts[0].Rejected != a[0].Rejected {
		t.Fatal("missing failed reply after restart")
	}
	view, _ := f.View(t.Context(), false)
	if view.Jobs[0].task("review").Attempts[0].Rejected != "" {
		t.Fatal("raw response in list")
	}
}

func TestResumeReviewFromSnapshot(t *testing.T) {
	j := devFixture()
	j.ID = "resume-sample"
	j.Spec.Team = []string{"lead", "coder"}
	j.Spec.Parallel = 2
	j.Team = map[string]Agent{"lead": {ID: "lead", Name: "lead"}, "coder": {ID: "coder", Name: "coder"}}
	j.State = "blocked"
	j.Stage = "review"
	j.Reason = "invalid_output"
	j.Tasks = append(j.Tasks, Task{Kind: "review", Assignment: Assignment{ID: "review", Agent: "lead", Depends: []string{"a"}}, State: "failed", Reason: j.Reason, Attempts: []Attempt{{Reason: j.Reason}, {Reason: j.Reason}, {Reason: j.Reason}}})
	// Optional replay from a read-only database. Only the review is simulated.
	// No project files are executed, no provider endpoints are used.
	if uri := os.Getenv("AGENTUM_REVIEW_FIXTURE"); uri != "" {
		db, err := sql.Open("sqlite", uri)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var b []byte
		if e := db.QueryRow("SELECT body FROM records WHERE kind='job' AND json_extract(CAST(body AS TEXT),'$.State')='blocked' AND json_extract(CAST(body AS TEXT),'$.Stage')='review' ORDER BY rowid DESC LIMIT 1").Scan(&b); e != nil {
			t.Fatal(e)
		}
		j = Job{}
		if e := json.Unmarshal(b, &j); e != nil {
			t.Fatal(e)
		}
	}
	if !j.canRetryReview() {
		t.Fatal("no resumable review")
	}
	if os.Getenv("AGENTUM_REVIEW_FIXTURE") != "" {
		copyJob := clone(j)
		placement := Placement{Class: "cloud"}
		copyJob.Optimization = nil
		r := *copyJob.task("review")
		before := buildCall(copyJob, r, placement, Catalog{})
		o := preset("balanced")
		copyJob.Optimization = &o
		copyJob.indexProject(nil)
		after := buildCall(copyJob, r, placement, Catalog{})
		t.Logf("Review payload in UTF-8 bytes before=%d balanced=%d (tool descriptions excluded)", len(before.Prompt), len(after.Prompt))
		if len(after.Prompt) >= len(before.Prompt) || after.Inspect == nil {
			t.Fatal("no reduction")
		}
	}
	original := checksum([]byte(payload(candidateFiles(j))))
	old := len(j.task("review").Attempts)
	reviewer := j.Spec.Team[1]
	j.Bindings = map[string]string{}
	for id, a := range j.Team {
		a.Model = "local/demo"
		a.RAM = 0
		a.VRAM = 0
		j.Team[id] = a
		j.Bindings[id] = "pin"
	}
	j.Version = 1
	var calls atomic.Int32
	f := setup(t, simulation{func(ctx context.Context, in Call) (string, error) {
		calls.Add(1)
		if in.Agent.ID != reviewer || !strings.Contains(in.System, "Проведи приёмку") || strings.Contains(in.Agent.Instructions, "spawn_task") {
			t.Error("unexpected stage")
		}
		return `{"accepted":true,"report":"simulated"}`, nil
	}})
	if err := f.db.Commit([]foundation.Record{record("job", j.ID, 1, j)}, foundation.Event{Type: "test.seed", Actor: "user", RunID: j.ID, Revision: 1}); err != nil {
		t.Fatal(err)
	}
	f.close()
	f.open()
	if _, err := f.Command(t.Context(), Request{Key: "invalid-reviewer", Action: "resume", ID: j.ID, Version: 1, Reviewer: "not-a-team-member"}); err != denied {
		t.Fatal("unapproved reviewer", err)
	}
	f.cmd(Request{Action: "resume", ID: j.ID, Version: 1, Reviewer: reviewer})
	after := f.wait(j.ID, "waiting_release")
	if checksum([]byte(payload(candidateFiles(after)))) != original || len(after.task("review").Attempts) != old+1 || calls.Load() != 1 || after.task("review").Agent != reviewer {
		t.Fatal("review replay failed")
	}
	t.Logf("Resumed from %d attempts, %d files unchanged, %d model call", old, len(candidateFiles(after)), calls.Load())
}
