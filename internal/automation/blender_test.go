package automation

import (
	"agentum/internal/devloop"
	"testing"
	"time"
)

func TestBlenderResume(t *testing.T) {
	j := devFixture()
	j.ID = "feedbbbb-abcd-4770-a64d-58111d4252da"
	j.State = "blocked"
	j.Development = &Development{}
	j.Spec.MCP = map[string]string{"mcp_blender_execute_blender_code": "old"}
	j.Tasks = append(j.Tasks, Task{Kind: "work", State: "failed", Assignment: Assignment{ID: "b", Prompt: "b.blend"}, Attempts: []Attempt{{Reason: "provider_error"}}}, Task{Kind: "work", State: "ready", Assignment: Assignment{ID: "join", Depends: []string{"a", "b"}}})
	c := Controller{root: t.TempDir(), runtime: devRuntime{}}
	if e := c.control(&j, Request{Action: "resume", Spec: Spec{MCP: map[string]string{"other": "new"}}}); e != denied {
		t.Fatal("expanded tool grant", e)
	}
	if e := c.control(&j, Request{Action: "resume", Blender: true}); e != nil {
		t.Fatal(e)
	}
	if !j.backgroundBlender() || j.Tasks[0].State != "done" || !j.ready(j.Tasks[1], time.Now()) || j.ready(j.Tasks[2], time.Now()) {
		t.Fatal("incorrect stage on resume")
	}
	call := Call{MCP: j.Spec.MCP}
	c.configureBlender(&j, &j.Tasks[1], &call)
	if call.Blender == nil || call.Blender.Stage != "b" || call.MCP != nil {
		t.Fatal("interactive MCP still active")
	}
	j.Tasks[1].State = "done"
	j.Tasks[2].State = "done"
	if e := prepareReview(&j); e != nil || j.task("@verify-1") == nil {
		t.Fatal("missing checks", e)
	}
	j.Development.Runs = []Trial{{Result: devloop.Result{Passed: true}}}
	j.task("@verify-1").State = "done"
	if e := prepareReview(&j); e != nil || j.task("review") == nil {
		t.Fatal("missing review", e)
	}
}
