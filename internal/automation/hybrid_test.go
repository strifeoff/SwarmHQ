package automation

import (
	"agentum/internal/devloop"
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestHybridReviewRepairAndRecheck(t *testing.T) {
	j := devFixture()
	j.Spec.Hybrid = true
	j.Spec.Team = []string{"lead", "coder", "peer"}
	j.Team = map[string]Agent{"lead": {ID: "lead", Model: "local/demo"}, "coder": {ID: "coder", Model: "local/demo"}, "peer": {ID: "peer", Model: "missing"}}
	j.Bindings = map[string]string{"lead": "pin", "coder": "pin"}
	j.State = "running"
	j.Spec.Parallel = 2
	j.Development = &Development{}
	o := preset("balanced")
	j.Optimization = &o
	for i, verify := range []string{"@verify-1", "@verify-2"} {
		if err := prepareReview(&j); err != nil || j.task(verify) == nil || j.task("review") != nil {
			t.Fatal("missing verification", err)
		}
		j.task(verify).State = "done"
		j.Development.Runs = append(j.Development.Runs, Trial{Result: devloop.Result{Passed: true}})
		if err := prepareReview(&j); err != nil {
			t.Fatal(err)
		}
		final := j.task("review")
		peer := j.task(final.Depends[0])
		if peer.Kind != "peer" || peer.Agent != "peer" || peer.Depends[0] != verify {
			t.Fatal("peer routing")
		}
		c := Controller{}
		c.replaceReviewer(&j, peer, simulation{}.Catalog(t.Context()))
		if peer.Agent != "lead" || j.independent(peer, "coder") {
			t.Fatal("offline reviewer fallback")
		}
		if err := validateAnswer(&j, peer, "iteration "+verify); err != nil {
			t.Fatal(err)
		}
		call := buildCall(j, *final, Placement{Class: "local"}, Catalog{})
		if !strings.Contains(call.Prompt, "iteration "+verify) || i == 1 && strings.Contains(call.Prompt, "iteration @verify-1") {
			t.Fatal("stale peer evidence")
		}
		if i == 1 {
			break
		}
		if err := validateAnswer(&j, final, payload(Review{false, "defect src/lib.js"})); err != nil {
			t.Fatal(err)
		}
		fix := j.task("@fix-1")
		if fix == nil || fix.Agent != "coder" || fix.Depends[0] != "@review-1" {
			t.Fatal("wrong owner")
		}
		if err := validateAnswer(&j, fix, `{"result":"fixed","edits":[{"path":"src/lib.js","old":"x=1","new":"x=2"}]}`); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHybridHandoffInboxAndCrossReview(t *testing.T) {
	var first, second, lead string
	var peers atomic.Int32
	sent, seen := make(chan struct{}), make(chan struct{})
	f := setup(t, simulation{func(ctx context.Context, c Call) (string, error) {
		switch {
		case strings.Contains(c.System, "Ты Прораб"):
			if c.Agent.Reasoning != "high" {
				return "", invalid
			}
			return payload(Plan{Summary: "test", Tasks: []Assignment{
				{ID: "a", Agent: first, Prompt: "algorithm", Criteria: "ok", Files: []string{"a.js"}, Depends: []string{}},
				{ID: "b", Agent: first, Prompt: "CSS", Criteria: "ok", Depends: []string{}, Files: []string{}},
			}}), nil
		case strings.Contains(c.System, "независимый рецензент"):
			if c.Board != nil || c.MCP != nil || (c.Agent.ID == first && !strings.Contains(c.Prompt, "b.css")) || (c.Agent.ID == second && !strings.Contains(c.Prompt, "a.js")) {
				return "", invalid
			}
			peers.Add(1)
			return "peer report " + c.Agent.Name, nil
		case strings.Contains(c.System, "Проведи приёмку"):
			if c.Agent.ID != lead || strings.Count(c.Prompt, "peer report") != 2 {
				return "", invalid
			}
			return payload(Review{true, "ok"}), nil
		}
		if c.Board == nil || c.Inbox == nil {
			return "", invalid
		}
		if c.Agent.ID == first {
			if c.Agent.Reasoning != "medium" {
				return "", invalid
			}
			if _, err := c.Board.Run(ctx, json.RawMessage(`{"action":"send","to":"b","text":"use class main"}`)); err != nil {
				return "", err
			}
			close(sent)
			select {
			case <-seen:
			case <-ctx.Done():
				return "", ctx.Err()
			}
			return payload(Output{"js", []Change{{"a.js", "let a=1"}}}), nil
		}
		if c.Agent.ID != second || c.Agent.Reasoning != "low" {
			return "", invalid
		}
		select {
		case <-sent:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		if !strings.Contains(c.Inbox(), "use class main") || c.Inbox() != "" {
			return "", invalid
		}
		if _, err := c.Board.Run(ctx, json.RawMessage(`{"action":"claim","path":"../escape.js"}`)); err != denied {
			return "", invalid
		}
		if got, err := c.Board.Run(ctx, json.RawMessage(`{"action":"claim","path":"A.js"}`)); err != nil || got != "Владелец: a" {
			return "", invalid
		}
		if _, err := c.Board.Run(ctx, json.RawMessage(`{"action":"claim","path":"b.css"}`)); err != nil {
			return "", err
		}
		close(seen)
		return payload(Output{"css", []Change{{"b.css", ".main{}"}}}), nil
	}})
	lead, first, second = f.agent("Lead"), f.agent("Кодер"), f.agent("Кодер 2")
	spec := seed(Developer, lead, first, second)
	spec.Pipeline = "initial"
	spec.Hybrid = true
	id := f.cmd(Request{Action: "start", Spec: spec})
	j := f.wait(id, "waiting_plan")
	f.cmd(Request{Action: "approve", ID: id, Version: j.Version})
	j = f.wait(id, "waiting_release")
	if peers.Load() != 2 || j.task("b").Agent != second || j.owner("b.css") != "b" || len(j.Messages) != 4 || j.usage()["peer"].Calls != 2 {
		t.Fatal("missing handoff/reviews", j.Messages)
	}
	if strings.Contains(j.incoming("a", time.Time{}), "use class main") {
		t.Error("wrong recipient")
	}
	f.close()
	f.open()
	restored, err := f.Get(id)
	if err != nil || len(restored.Messages) != 4 || restored.task("b").Files[0] != "b.css" {
		t.Fatal("board not restored")
	}
}

func TestHybridPolicies(t *testing.T) {
	j := Job{Spec: Spec{Mode: Developer, Pipeline: "initial", Team: []string{"a", "b"}, Hybrid: true, Parallel: 3},
		Team:     map[string]Agent{"a": {ID: "a", Role: "Coder", Model: "local/demo"}, "b": {ID: "b", Role: "Coder 2", Model: "ext/demo"}},
		Bindings: map[string]string{"a": "pin", "b": "remote"},
		Tasks:    []Task{{Kind: "work", State: "running", Assignment: Assignment{ID: "foo", Agent: "a", Files: []string{"a.js"}}}, {Kind: "work", State: "ready", Assignment: Assignment{ID: "bar", Agent: "a"}}}}
	c := Controller{}
	cat := simulation{}.Catalog(t.Context())
	other := j.task("bar")
	for _, scenario := range []string{"external", "pinned", "changed", "mcp", "started", "manual"} {
		check := clone(j)
		check.Spec.External = true
		task := check.task("bar")
		switch scenario {
		case "external":
			check.Spec.External = false
		case "pinned":
			task.Pinned = true
		case "changed":
			check.Bindings["b"] = "other"
		case "mcp":
			check.Spec.MCP = map[string]string{"tool": "session"}
		case "started":
			task.Attempts = []Attempt{{Agent: "a"}}
		case "manual":
			check.Spec.Strategy = "manual"
		}
		c.rebalance(&check, task, cat, time.Now())
		if task.Agent != "a" {
			t.Fatal(scenario)
		}
	}
	if err := validateAnswer(&j, other, payload(Output{"overwrite", []Change{{"A.js", "x"}}})); err != denied {
		t.Fatal("reserved file overwritten")
	}
	j.Spec.External = true
	c.rebalance(&j, other, cat, time.Now())
	if other.Agent != "b" {
		t.Fatal("idle approved worker ignored")
	}
	if effortFor(Task{Assignment: Assignment{Prompt: "README"}}, cat.Models[0]) != "none" || effortFor(Task{Kind: "repair"}, cat.Models[1]) != "high" {
		t.Fatal("effort")
	}
}
