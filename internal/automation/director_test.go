package automation

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func sampleTeamJob() Job {
	return Job{
		ID: "graph", Version: 4, State: "running",
		Spec: Spec{Mode: Developer, Pipeline: "initial", Strategy: "assisted", ChatRoles: []string{"Lead", "A", "B"}, Team: []string{"l", "a", "b"}, Lead: "l"},
		Team: map[string]Agent{"l": {ID: "l", Role: "Прораб"}, "a": {ID: "a", Role: "Кодер"}, "b": {ID: "b", Role: "Кодер 2"}},
		Tasks: []Task{
			{Kind: "plan", State: "done", Assignment: Assignment{ID: "plan", Agent: "l"}},
			{Kind: "work", State: "done", Result: "stable", Assignment: Assignment{ID: "api", Agent: "a", Prompt: "contract", Criteria: "ok", Files: []string{"api.js"}}},
			{Kind: "work", State: "running", Assignment: Assignment{ID: "ui", Agent: "b", Prompt: "frontend", Criteria: "ok", Depends: []string{"api"}}, Attempts: []Attempt{{Agent: "b"}}},
		},
	}
}

func TestDirectorWorkerHelp(t *testing.T) {
	j := sampleTeamJob()
	work := j.task("ui")
	if err := validateAnswer(&j, work, `{"request":"need adapter"}`); err != nil {
		t.Fatal(err)
	}
	work = j.task("ui")
	lead := j.task(work.Help)
	if lead == nil || lead.Agent != "l" || j.ready(*work, time.Now()) {
		t.Fatal("request did not block worker")
	}
	bad := []string{
		`{"action":"update_plan","text":"fix","tasks":[{"id":"helper","agent":"a","prompt":"write","criteria":"ok","depends":["ui"]}]}`,
		`{"action":"update_plan","text":"fix","tasks":[{"id":"helper","agent":"a","prompt":"write","criteria":"ok","files":["api.js"]}]}`,
		`{"action":"update_plan","text":"fix","agent":"outside"}`,
		`{"action":"complete_project"}`,
	}
	for _, raw := range bad {
		if validateAnswer(&j, lead, raw) == nil || len(j.Tasks) != 4 || work.Prompt != "frontend" || work.Help == "" {
			t.Fatal("invalid plan applied", raw)
		}
	}
	if err := validateAnswer(&j, lead, `{"action":"update_plan","text":"use adapter","tasks":[{"id":"helper","agent":"a","prompt":"write","criteria":"ok","depends":["api"],"files":["adapter.js"]}]}`); err != nil {
		t.Fatal(err)
	}
	j = clone(j)
	work = j.task("ui")
	if j.ready(*work, time.Now()) || !j.ready(*j.task("helper"), time.Now()) || j.task("api").Result != "stable" || !strings.Contains(work.Prompt, "use adapter") {
		t.Fatal(j.Tasks)
	}
	j.task("helper").State = "done"
	if !j.ready(*work, time.Now()) || j.canAskLead(*work) {
		t.Fatal("repeated escalation or blocked target")
	}
}

func TestDirectorProposalVersionAndControl(t *testing.T) {
	j := sampleTeamJob()
	c := Controller{jobs: map[string]Job{}}
	propose := func(d Directive, version int64) error {
		c.jobs["decision"] = Job{State: "completed", FocusVersion: version, Decision: &d, Spec: Spec{Direct: &Direction{Active: j.ID}}}
		return c.applyDirective(&j, "decision")
	}
	change := Directive{Action: "reassign_task", Task: "ui", Agent: "a"}
	if propose(change, 2) == nil || j.task("ui").State != "running" {
		t.Fatal("stale proposal changed running task")
	}
	if err := propose(change, 4); err != nil || j.task("ui").Agent != "a" || j.task("ui").State != "ready" {
		t.Fatal(err, j.Tasks)
	}
	if propose(Directive{Action: "pause_task", Task: "ui"}, 4) != nil || j.task("ui").State != "held" {
		t.Fatal("pause")
	}
	if propose(Directive{Action: "resume_task", Task: "ui"}, 4) != nil || j.task("ui").State != "ready" {
		t.Fatal("resume")
	}
	if propose(Directive{Action: "complete_project"}, 4) == nil {
		t.Fatal("approval bypassed")
	}
	if propose(Directive{Action: "cancel_task", Task: "api"}, 4) == nil || j.task("api").Result != "stable" {
		t.Fatal("removed completed dependency")
	}
}

func TestDirectorReadOnlyChoice(t *testing.T) {
	f := setup(t, simulation{func(ctx context.Context, in Call) (string, error) {
		if len(in.MCP) > 0 || in.RoleGrant != "" || in.ReadTool || len(in.Files) > 0 || !strings.Contains(in.System, "оркестратор Agentum") {
			t.Error("wrong routing context")
		}
		return `{"action":"reply","text":"Ответ без делегирования"}`, nil
	}})
	// Use a chat catalog to exercise creation, permissions and durable single-turn output.
	f.mu.Lock()
	cat := f.rt.Catalog(t.Context())
	cat.Roles = []Agent{{Name: "Lead", Model: "local/demo"}}
	s := Spec{Mode: Single, Parallel: 1, Goal: "Обсудим?", ChatRoles: []string{"Lead"}, Strategy: "assisted", Direct: &Direction{}}
	j, err := f.create(s, cat, uuid.NewString())
	if err == nil {
		j.Version = 0
		err = f.save(&j, "test")
	}
	f.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	got := f.wait(j.ID, "completed")
	if got.Decision == nil || got.Report != "Ответ без делегирования" || len(got.Tasks) != 1 || len(got.Tasks[0].Attempts) != 1 {
		t.Fatal(got)
	}
	f.close()
	f.open()
	if got, _ = f.Get(j.ID); got.Decision == nil || got.Decision.Action != "reply" {
		t.Fatal("lost direct response")
	}
}

func TestDirectorLiveDependency(t *testing.T) {
	f := setup(t, simulation{func(ctx context.Context, in Call) (string, error) {
		switch {
		case strings.Contains(in.System, "Ты координатор разработки"):
			if len(in.MCP) > 0 || in.RoleGrant != "" {
				t.Error("coordination should not receive tools")
			}
			return `{"action":"update_plan","text":"use the adapter","tasks":[{"id":"adapter","agent":"a","prompt":"write adapter","criteria":"ok","files":["adapter.js"]}]}`, nil
		case strings.Contains(in.System, "Проведи приёмку"):
			return `{"accepted":true,"report":"done"}`, nil
		case in.Agent.ID == "a":
			return `{"result":"adapter ready","changes":[{"path":"adapter.js","content":"export const n = 1"}]}`, nil
		case strings.Contains(in.Prompt, "use the adapter"):
			if !strings.Contains(in.Prompt, "adapter ready") {
				t.Error("worker did not receive prerequisite")
			}
			return `{"result":"integrated","changes":[{"path":"ui.js","content":"console.log(1)"}]}`, nil
		default:
			return `{"request":"need adapter"}`, nil
		}
	}})
	j := sampleTeamJob()
	j.ID = uuid.NewString()
	j.Version = 0
	j.Spec.Parallel = 2
	j.Spec.Goal = "write UI"
	j.Bindings = map[string]string{}
	j.Tasks[2].State = "ready"
	j.Tasks[2].Attempts = nil
	for id, a := range j.Team {
		a.Model = "local/demo"
		j.Team[id] = a
		j.Bindings[id] = "pin"
	}
	f.mu.Lock()
	err := f.save(&j, "test")
	f.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	got := f.wait(j.ID, "waiting_release")
	if len(got.task("ui").Attempts) != 2 || got.task("adapter").State != "done" || got.task("api").Result != "stable" || got.Adjustments != 1 {
		t.Fatal(got.Tasks)
	}
}
func TestDirectorRejectsOutOfScope(t *testing.T) {
	for _, s := range []string{`{"action":"pause_task","task":"x"}`, `{"action":"create_plan","scope":"anything"}`, `{"action":"reply","text":"ok","grant":true}`, `{"action":"run_shell"}`, `{"action":"ask_user","options":["A"]}`} {
		if _, err := decodeDirective(s, false); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
	j := sampleTeamJob()
	j.Spec.Direct = &Direction{Solo: true}
	call := j.directorCall(Call{Placement: Placement{Tools: true}})
	if len(call.DirectTools) == 0 {
		t.Fatal("missing native tools")
	}
	for _, tool := range call.DirectTools {
		if tool.Function.Name == "delegate_task" {
			t.Fatal("solo tool escaped")
		}
	}
}
