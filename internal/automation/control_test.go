package automation

import (
	"agentum/internal/devloop"
	"strings"
	"testing"
)

func TestMissingPriority(t *testing.T) {
	raw := `{"summary":"summary","question":"","tasks":[{"id":"a","prompt":"task","agent":"a","criteria":"ok","depends":[]}]}`
	var p Plan
	if !planWithPriority([]byte(raw), &p) || p.Tasks[0].Priority != 50 {
		t.Fatal(p)
	}
	for _, bad := range []string{`"unknown":true,`, `"id":"b",`, `"priority":null,`, `"priority":"50",`} {
		if planWithPriority([]byte(strings.Replace(raw, `"id"`, bad+`"id"`, 1)), &p) {
			t.Fatal(bad)
		}
	}
}

func TestValidatedLargeWorkAndVersionGate(t *testing.T) {
	j := Job{Spec: Spec{Mode: Developer, Pipeline: "initial"}, Tasks: []Task{{Kind: "work", Assignment: Assignment{ID: "first", Agent: "one"}}}}
	files := []Change{{Path: "src/test.js", Content: strings.Repeat("x", 150<<10)}}
	if err := validateAnswer(&j, &j.Tasks[0], payload(Output{Result: "ok", Changes: files})); err != nil {
		t.Fatal(err)
	}
	j.Development = &Development{Runs: []Trial{{Revision: j.revision(), Result: devloop.Result{Passed: true}}}}
	if !j.checkedRevision() {
		t.Fatal("verified snapshot rejected")
	}
	j.Tasks[0].Changes[0].Content += "more"
	if j.checkedRevision() {
		t.Fatal("accepted a different snapshot")
	}
	if err := validateAnswer(&j, &Task{Kind: "review"}, `{"accepted":true,"report":"ok"}`); err == nil {
		t.Fatal("stale acceptance")
	}
}
func TestRuleContextAndCorrection(t *testing.T) {
	j := Job{Spec: Spec{Mode: Developer}, Sources: []Source{{Path: "src/test.ts", Text: "let answer = 42"}}, Optimization: &Optimization{Profiles: map[string]string{"model": "strict"}}, Development: &Development{}}
	c := Call{Placement: Placement{Ref: "model", Class: "local"}}
	j.applyRules(&c, Task{Kind: "work"}, false)
	if c.Profile != "strict" || !strings.Contains(c.System, "TypeScript") {
		t.Fatal(c.System)
	}
	c.RoleGrant = "secret"
	c.Desktop = true
	j.applyRules(&c, Task{Kind: "review"}, false)
	if c.RoleGrant != "" || c.Desktop {
		t.Fatal("review inherited tools")
	}
	step := Task{Kind: "repair", Attempts: []Attempt{{Reason: "invalid_output"}}}
	bad := `{"result":"update","edits":[{"path":"src/test.ts","old":"let answer = 41","new":"let answer = 43"}]}`
	err := applyRepair(&j, &step, bad)
	step.reject(bad, err)
	if !step.pendingFormat() || !strings.Contains(step.Attempts[0].Diagnostic, "let answer = 42") {
		t.Fatal(err, step.Attempts)
	}
	if _, err := decodeDirective(`{"action":"operator","reason":"process one request"}`, false); err != nil {
		t.Fatal(err)
	}
}
