package automation

import (
	"agentum/internal/devloop"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeveloperRoutes(t *testing.T) {
	c := Controller{root: t.TempDir()}
	for p, s := range map[string]string{"app.js": "let x=2", "settings.json": "{}", "config.json": `{"api_key":"example"}`, "package.json": `{"scripts":{"test":"node --test"}}`} {
		if err := os.WriteFile(filepath.Join(c.root, p), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for goal, want := range map[string]string{"Как работает app.js?": "inspect", "Исправь app.js": "quick", "Создай сайт": "new", "Составь план": "plan", "Запусти тесты": "run", "статус": "status", "Добавь авторизацию": "team"} {
		r := c.Route(goal, "auto")
		if r.Intent != want {
			t.Fatalf("%s => %#v", goal, r)
		}
		if want == "inspect" && (len(r.Paths) != 2 || r.Paths[0] != "app.js" || len(r.Scripts) != 1) {
			t.Fatalf("%+v", r)
		}
	}
	if len(c.Route("Как работает app.js?", "consult").Paths) != 0 {
		t.Fatal("unexpected context")
	}
}

func TestAutomaticCheckpoint(t *testing.T) {
	c := Controller{root: t.TempDir(), runtime: devRuntime{}}
	p := filepath.Join(c.root, "index.html")
	put := func(s string) {
		t.Helper()
		if e := os.WriteFile(p, []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	put("old")
	j := devFixture()
	j.AutoApply = true
	j.Spec.Pipeline = "maintenance"
	j.Spec.Paths = []string{"index.html"}
	j.Sources, _ = snapshot(c.root, j.Spec.Paths)
	j.Development = &Development{Runs: []Trial{{Result: devloop.Result{Passed: true}}}}
	j.VerifiedBase = projectBase(c.root, nil)
	put("manual")
	if c.writePatch(&j, false) == nil {
		t.Fatal("overwritten manual edits")
	}
	put("old")
	if e := c.writePatch(&j, false); e != nil {
		t.Fatal(e)
	}
	if !j.Applied || j.State != "completed" {
		t.Fatal("state")
	}
	if data, _ := os.ReadFile(p); string(data) != "<h1>demo</h1>" {
		t.Fatal("wrong content")
	}
	put("manual")
	if c.writePatch(&j, true) == nil {
		t.Fatal("overwritten after release")
	}
	put("<h1>demo</h1>")
	if e := c.writePatch(&j, true); e != nil {
		t.Fatal(e)
	}
	if data, _ := os.ReadFile(p); string(data) != "old" {
		t.Fatal("bad restore")
	}
	if _, err := os.Stat(filepath.Join(c.root, "src", "lib.js")); !os.IsNotExist(err) {
		t.Fatal("unexpected generated file")
	}
}

func TestHoldResumeRemove(t *testing.T) {
	j := devFixture()
	j.State = "running"
	j.Tasks[0].State = "running"
	j.Tasks = append(j.Tasks, Task{Kind: "work", State: "ready", Assignment: Assignment{ID: "b"}}, Task{Kind: "work", State: "ready", Assignment: Assignment{ID: "c", Depends: []string{"b"}}})
	if e := editStep(&j, Request{Action: "hold_step", Task: "a"}); e != nil || j.task("a").State != "held" || j.task("b").State != "ready" {
		t.Fatal(e, j.Tasks)
	}
	if e := editStep(&j, Request{Action: "remove_step", Task: "b"}); e == nil {
		t.Fatal("removed dependency")
	}
	if e := editStep(&j, Request{Action: "remove_step", Task: "c"}); e != nil || j.task("c") != nil {
		t.Fatal(e)
	}
	if e := editStep(&j, Request{Action: "resume_step", Task: "a"}); e != nil || j.task("a").State != "ready" {
		t.Fatal(e)
	}
}

func TestAmendKeepsUnrelatedWork(t *testing.T) {
	j := devFixture()
	j.State = "running"
	j.Tasks = append(j.Tasks, Task{Kind: "work", State: "done", Assignment: Assignment{ID: "b"}}, Task{Kind: "work", State: "running", Assignment: Assignment{ID: "c", Depends: []string{"a"}}})
	if e := amend(&j, Request{Task: "a", Value: "change"}); e != nil {
		t.Fatal(e)
	}
	if j.task("b").State != "done" || j.task("c").State != "ready" || !strings.Contains(j.task("a").Prompt, "change") || len(j.task("a").Changes) == 0 {
		t.Fatal(j.Tasks)
	}
	if e := amend(&j, Request{Value: "later"}); e != nil || len(j.Tasks[3].Depends) != 3 {
		t.Fatal(j.Tasks, e)
	}
}
