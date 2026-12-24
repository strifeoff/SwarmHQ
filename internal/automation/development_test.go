package automation

import (
	"agentum/internal/devloop"
	"testing"
)

type devRuntime struct{ simulation }

func (devRuntime) AllowsDevelopment() bool { return true }

func devFixture() Job {
	return Job{State: "waiting_plan", Spec: Spec{Mode: Developer, Pipeline: "initial", Lead: "lead", ChatRoles: []string{"lead", "coder"}},
		Tasks: []Task{{Kind: "work", State: "done", Assignment: Assignment{ID: "a", Agent: "coder"}, Changes: []Change{{"src/lib.js", "exports.x=1"}, {"index.html", "<h1>demo</h1>"}}}}}
}

func TestDevelopmentConsent(t *testing.T) {
	c := Controller{root: t.TempDir(), runtime: simulation{}}
	j := devFixture()
	allow := Request{Action: "develop", Value: "allow-local-execution"}
	if c.control(&j, allow) != denied {
		t.Fatal("policy bypass")
	}
	c.runtime = devRuntime{}
	if c.control(&j, Request{Action: "develop"}) != denied {
		t.Fatal("missing confirmation")
	}
	other := devFixture()
	other.Spec.ChatRoles = nil
	if c.control(&other, allow) != denied {
		t.Fatal("non-chat approval")
	}
	if c.control(&j, Request{Action: "approve"}) != nil || j.Development != nil {
		t.Fatal("simple approval enabled execution")
	}
	if c.control(&j, allow) != conflict {
		t.Fatal("already started")
	}
	j.State = "needs_revision"
	j.Tasks = append(j.Tasks, Task{Kind: "review", Assignment: Assignment{ID: "review"}})
	if err := c.control(&j, allow); err != nil || j.Development == nil || len(j.Tasks) != 1 {
		t.Fatal(err)
	}
	if err := prepareReview(&j); err != nil || j.task("@verify-1") == nil {
		t.Fatal(err)
	}
	j.State = "waiting_release"
	if c.control(&j, Request{Action: "approve"}) != conflict {
		t.Fatal("unverified release")
	}
}

func TestDevelopmentRepair(t *testing.T) {
	j := devFixture()
	j.Development = &Development{Runs: []Trial{{}}}
	queueRepair(&j, &Task{Kind: "verify"}, "failure in src/lib.js")
	fix := j.task("@fix-1")
	if fix == nil || fix.Agent != "coder" {
		t.Fatal("wrong owner")
	}
	for _, bad := range []string{
		`{"result":"bad","changes":[{"path":"../x.js","content":"1"}]}`,
		`{"result":"bad","changes":[{"path":"src/lib.js","content":"2"},{"path":"src/lib.js","content":"1"}]}`,
		`{"result":"bad","changes":[{"path":"src/lib.js","content":"2"}],"edits":[{"path":"index.html","old":"not found","new":"ignored"}]}`,
		`{"result":"bad","junk":true}`,
	} {
		if validateAnswer(&j, fix, bad) == nil || candidateFiles(j)["src/lib.js"] != "exports.x=1" {
			t.Fatal("non-atomic repair", bad)
		}
	}
	if err := validateAnswer(&j, fix, `{"result":"done","edits":[{"path":"src/lib.js","old":"x=1","new":"x=2"}]}`); err != nil {
		t.Fatal(err)
	}
	if got := candidateFiles(j); len(got) != 2 || got["src/lib.js"] != "exports.x=2" {
		t.Fatal(got)
	}
	if prepareReview(&j) != nil || j.task("@verify-2") == nil {
		t.Fatal("no verification")
	}
	j.task("@verify-2").State = "done"
	j.Development.Runs = append(j.Development.Runs, Trial{Result: devloop.Result{Passed: true}})
	if prepareReview(&j) != nil || j.task("review") == nil {
		t.Fatal("no review")
	}
	if err := validateAnswer(&j, j.task("review"), `{"accepted":false,"report":"incorrect UI"}`); err != nil || j.task("@fix-2") == nil || j.task("review") != nil {
		t.Fatal("no repair after rejection", err)
	}
	if err := validateAnswer(&j, j.task("@fix-2"), `{"result":"none","edits":[],"changes":[]}`); err != nil || j.Reason != "repair_unchanged" {
		t.Fatal("no-op", err)
	}
}
func TestDevelopmentRepeated(t *testing.T) {
	j := devFixture()
	j.Development = &Development{}
	for _, d := range []string{"1s", "2s", "3s"} {
		queueRepair(&j, &Task{Kind: "verify"}, "install "+d+"\ntest · failed · 1\nassert in "+d)
	}
	if j.State != "needs_revision" || j.Reason != "repair_repeated" || j.Development.Repairs != 2 {
		t.Fatal(j.Reason)
	}
}
