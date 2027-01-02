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

func TestConversationalDeveloperRoutes(t *testing.T) {
	for goal, want := range map[string]string{
		"Так давай сделаем онлайн покер техасский холдем чтоб мы с друзьями могли норм сыграть": "new",
		"Привет! Давайте создадим сайт с кнопкой входа":                                         "new",
		"Сможешь разработать приложение для учёта заказов?":                                     "new",
		"Давай сделаем проект, как в примере":                                                   "new",
		"Соберём вместе сервис с нуля?":                                                         "new",
		"Давай сделаем кнопку светлее":                                                          "quick",
		"Сделай текст поменьше":                                                                 "quick",
		"Давай реализуем авторизацию в текущем проекте":                                         "team",
		"Как мы сделаем сайт?":                                                                  "inspect",
		"Объясни, как сделать онлайн игру":                                                      "inspect",
		"Давай обсудим, как написать игру":                                                      "inspect",
		"Что если мы сделаем приложение?":                                                       "inspect",
		"Давай сделаем только план":                                                             "plan",
		"Как работает этот скрипт?":                                                             "inspect",
		"Продолжи": "resume",
	} {
		if got := classify(goal); got != want {
			t.Errorf("%s => %s, want %s", goal, got, want)
		}
	}
}

func TestDeveloperDelegatesLeadOnlyPlan(t *testing.T) {
	j := Job{Spec: Spec{Mode: Developer, Strategy: "assisted", Pipeline: "initial", Lead: "chat-0",
		Team: []string{"chat-0", "chat-1", "chat-2", "chat-3"}, ChatRoles: []string{"Прораб", "Кодер", "Кодер 2", "Ревьюер"}},
		Team: map[string]Agent{"chat-0": {Role: "Прораб"}, "chat-1": {Role: "Кодер"}, "chat-2": {Role: "Кодер 2"}, "chat-3": {Role: "Ревьюер"}}}
	plan := Plan{Summary: "План", Tasks: []Assignment{
		{ID: "api", Agent: "chat-0", Prompt: "API", Criteria: "OK", Files: []string{"api.js"}, Depends: []string{}},
		{ID: "ui", Agent: "chat-0", Prompt: "UI", Criteria: "OK", Depends: []string{"api"}},
	}}
	if err := validateAnswer(&j, &Task{Kind: "plan"}, payload(plan)); err != nil {
		t.Fatal(err)
	}
	if j.State != "waiting_plan" || len(j.Tasks) != 2 || j.Tasks[0].Agent != "chat-1" || j.Tasks[1].Agent != "chat-2" || j.Tasks[0].Files[0] != "api.js" || j.Tasks[1].Depends[0] != "api" {
		t.Fatal(j.Tasks)
	}
	plan.Tasks[1].Agent = "chat-1"
	j.delegateLeadPlan(plan.Tasks)
	if plan.Tasks[0].Agent != "chat-0" || plan.Tasks[1].Agent != "chat-1" {
		t.Fatal("mixed plan overwritten")
	}
	plan.Tasks[1].Agent = "chat-0"
	j.Spec.Strategy = "manual"
	j.delegateLeadPlan(plan.Tasks)
	if plan.Tasks[0].Agent != "chat-0" {
		t.Fatal("manual assignment overwritten")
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
