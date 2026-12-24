package automation

import (
	"agentum/internal/devloop"
	"context"
	"strings"
	"testing"
	"time"
)

func economicalJob() Job {
	j := devFixture()
	j.State = "running"
	j.Spec.Team = []string{"lead", "coder"}
	j.Spec.External = true
	j.Team = map[string]Agent{"lead": {ID: "lead", Name: "lead", Model: "ext/demo"}, "coder": {ID: "coder", Name: "coder", Model: "local/demo"}}
	j.Bindings = map[string]string{"lead": "remote", "coder": "pin"}
	j.Tasks[0].Changes = append(j.Tasks[0].Changes, Change{"src/main.js", "import './lib.js'\nrun()"}, Change{"src/big.js", strings.Repeat("NOT_FOR_LEAD", 3000)})
	j.configure(preset("balanced"), simulation{}.Catalog(context.Background()))
	return j
}
func TestCompactAuditAndTools(t *testing.T) {
	j := economicalJob()
	if err := prepareReview(&j); err != nil {
		t.Fatal(err)
	}
	a := &j.Tasks[1]
	if a.Kind != "audit" || a.Agent != "coder" || j.ready(*j.task("review"), time.Now()) {
		t.Fatal("missing local dependency")
	}
	in := buildCall(j, *a, Placement{Class: "local"}, Catalog{})
	if !strings.Contains(in.Prompt, "NOT_FOR_LEAD") || in.MCP != nil {
		t.Fatal("missing local code")
	}
	if validateAnswer(&j, a, "checked locally") != nil {
		t.Fatal("audit")
	}
	review := *j.task("review")
	out := buildCall(j, review, Placement{Class: "cloud"}, Catalog{})
	if !strings.Contains(out.Prompt, "checked locally") || strings.Contains(out.Prompt, "NOT_FOR_LEAD") || out.Inspect == nil || len(out.Inspect.Tools()) != 8 {
		t.Fatal("incorrect evidence")
	}
	for _, tool := range out.Inspect.Tools() {
		if tool.Name() != "read_file_range" {
			continue
		}
		if _, err := tool.Run(t.Context(), []byte(`{"path":"../outside.js","start":1,"end":2}`)); err == nil {
			t.Fatal("escaped")
		}
		text, err := tool.Run(t.Context(), []byte(`{"path":"src/main.js","start":2,"end":2}`))
		if err != nil || text != "run()" {
			t.Fatal(text, err)
		}
	}
	before := len(j.Tasks)
	j.addAudit(&review)
	if !j.Memory.Reused || len(j.Tasks) != before {
		t.Fatal("cache miss")
	}
	files := candidateFiles(j)
	j.Tasks[0].Changes[0].Content = "exports.x=2"
	j.indexProject(files)
	if j.Memory.Files["src/main.js"].Status != "affected" || j.Memory.Files["src/big.js"].Status != "same" || j.Memory.Files["src/lib.js"].Version != 2 || j.Memory.Analysis != "" {
		t.Fatal("stale memory", j.Memory.Files)
	}
	delta := j.extractFiles("", 5000)
	if delta["src/big.js"] != "" || !strings.Contains(delta["src/lib.js"], "exports.x=2") || delta["src/main.js"] == "" {
		t.Fatal("wrong delta")
	}
	j.addAudit(&review)
	if len(j.Tasks) != before+1 {
		t.Fatal("stale cache")
	}
}
func TestProjectAuditCache(t *testing.T) {
	makeRun := func(id string) Job {
		j := economicalJob()
		j.ID = id
		if err := prepareReview(&j); err != nil {
			t.Fatal(err)
		}
		return j
	}
	old := makeRun("original")
	old.State = "completed"
	old.Memory.Analysis = "evidence only"
	c := Controller{jobs: map[string]Job{old.ID: old}}
	next := makeRun("next")
	if !c.reuseAudit(&next, &next.Tasks[1]) || next.task("review").State != "ready" || next.Memory.Analysis != "evidence only" {
		t.Fatal("failed to reuse analysis independently of approval")
	}
	for _, modify := range []func(*Job){
		func(j *Job) { j.Bindings["lead"] = "different" },
		func(j *Job) { j.Tasks[0].Changes[0].Content = "changed" },
		func(j *Job) { j.Optimization.Cache = false },
	} {
		n := economicalJob()
		n.ID = "different"
		modify(&n)
		if err := prepareReview(&n); err != nil {
			t.Fatal(err)
		}
		if c.reuseAudit(&n, &n.Tasks[1]) {
			t.Fatal("wrong cache scope")
		}
	}
}

func TestEconomySettingsAndAccounting(t *testing.T) {
	f := setup(t, simulation{})
	v, _ := f.View(t.Context(), true)
	if v.Optimization.Mode != "balanced" || v.Optimization.Context != 8000 {
		t.Fatal(v.Optimization)
	}
	opt := preset("economy")
	f.cmd(Request{Action: "optimize", Optimization: &opt})
	f.close()
	f.open()
	v, _ = f.View(t.Context(), true)
	if v.Optimization.Mode != "economy" || v.Optimization.Context != 4000 {
		t.Fatal(v.Optimization)
	}
	if _, err := f.Command(t.Context(), Request{Action: "optimize", Key: "old-settings", Optimization: &opt}); err != conflict {
		t.Fatal("settings collision")
	}
	j := economicalJob()
	j.Tasks[0].Attempts = []Attempt{{Agent: "coder", Input: 10, Output: 9}, {Agent: "lead", Input: 100, Output: 10, FormatOnly: true}}
	j.Checks = []Check{{Input: 7, Output: 3}, {Summary: "programmatic"}}
	u := j.usage()
	if u["work"].Local != 19 || u["format"].Cloud != 110 || u["monitor"].Lead != 10 || u["monitor"].Calls != 1 {
		t.Fatal(u)
	}
}
func TestProgrammaticCheck(t *testing.T) {
	f := setup(t, simulation{func(context.Context, Call) (string, error) { t.Error("paid check while healthy"); return "", invalid }})
	j := economicalJob()
	j.ID = "normal"
	now := time.Now()
	j.Tasks[0].State = "running"
	j.Tasks[0].Attempts = []Attempt{{ID: "run", Start: now.Add(-6 * time.Minute)}}
	f.mu.Lock()
	defer f.mu.Unlock()
	l := &lease{attempt: "run", Live: Live{Phase: "writing", LastActivity: now, Text: "more data", Generated: 104}}
	f.jobs[j.ID] = j
	f.active["normal/a"] = l
	f.supervise(f.rt.Catalog(t.Context()), now)
	got := f.jobs[j.ID].Checks
	if len(got) != 1 || got[0].Input != 0 || len(f.active) != 1 {
		t.Fatal("unnecessary model call")
	}
	l.toolRepeats = 3
	if observe(j.Tasks[0], l, now, time.Minute).Risk != "loop" {
		t.Fatal("missed repeated tool")
	}
}
func TestRepairEscalation(t *testing.T) {
	j := economicalJob()
	j.Development = &Development{Runs: []Trial{{Result: devloop.Result{}}}}
	for n := 0; n < 3; n++ {
		queueRepair(&j, &Task{Assignment: Assignment{ID: "check"}, Kind: "verify"}, "failure in src/lib.js")
		if n < 2 && j.Tasks[len(j.Tasks)-1].Agent != "coder" {
			t.Fatal("wrong owner")
		}
	}
	route := j.task("@route-3")
	if route == nil || route.Agent != "lead" {
		t.Fatal("no escalation")
	}
	if err := validateAnswer(&j, route, `{"agent":"coder","strategy":"fix import"}`); err != nil || !strings.Contains(j.task("@fix-3").Criteria, "fix import") {
		t.Fatal(err)
	}
}
