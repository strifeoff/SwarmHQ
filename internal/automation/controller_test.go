package automation

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentum/internal/core"
	"agentum/internal/foundation"
	"agentum/internal/mesh"
	"github.com/google/uuid"
)

type simulation struct {
	run func(context.Context, Call) (string, error)
}

func (simulation) Catalog(context.Context) Catalog {
	return Catalog{Models: []Placement{{Ref: "local/demo", Class: "local", Worker: "desktop", Status: "available", Binding: "pin", Slots: 3, Resources: &mesh.Resources{RAM: 8000, Free: 4000}}, {Ref: "ext/demo", Class: "cloud", Worker: "remote", Status: "available", Binding: "remote", Slots: 1}}}
}
func (s simulation) Execute(ctx context.Context, in Call, emit func(string)) (Reply, error) {
	emit("partial")
	text, err := s.run(ctx, in)
	return Reply{Text: text, Input: 12, Output: 4}, err
}

type fixture struct {
	t          *testing.T
	root, base string
	rt         simulation
	*Controller
	db *foundation.Engine
}

func (f *fixture) open() {
	var err error
	f.db, err = foundation.Open(f.base, f.root, "dev", nil)
	if err != nil {
		f.t.Fatal(err)
	}
	f.Controller, err = Open(f.db, f.root, f.rt)
	if err != nil {
		f.t.Fatal(err)
	}
}
func (f *fixture) close() {
	f.Close()
	if err := f.db.Close(); err != nil {
		f.t.Fatal(err)
	}
}
func setup(t *testing.T, sim simulation) *fixture {
	t.Helper()
	f := &fixture{t: t, root: t.TempDir(), base: t.TempDir(), rt: sim}
	f.open()
	t.Cleanup(f.close)
	return f
}
func (f *fixture) cmd(r Request) string {
	f.t.Helper()
	if r.Key == "" {
		r.Key = uuid.NewString()
	}
	id, err := f.Command(f.t.Context(), r)
	if err != nil {
		f.t.Fatalf("command %s: %v", r.Action, err)
	}
	return id
}
func (f *fixture) agent(role string) string {
	return f.cmd(Request{Action: "agent", Agent: Agent{Name: role, Role: role, Model: "local/demo"}})
}
func (f *fixture) wait(id, state string) Job {
	f.t.Helper()
	var j Job
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
		j, _ = f.Get(id)
		if j.State == state {
			return j
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.t.Fatalf("expected %s got %s (%s) %s", state, j.State, j.Stage, j.Reason)
	return j
}
func seed(mode string, ids ...string) Spec {
	return Spec{Goal: "Goal", Mode: mode, Lead: ids[0], Team: ids, Parallel: 2, Strategy: "automatic"}
}

func TestShortAnswerRecoversRepeatedQuestion(t *testing.T) {
	var calls atomic.Int32
	f := setup(t, simulation{func(ctx context.Context, in Call) (string, error) {
		if calls.Add(1) == 2 && (!strings.Contains(in.Prompt, "Подходит 8×8?") || !strings.Contains(in.Prompt, "ДА") || !strings.Contains(in.Prompt, "Рекомендация")) {
			return "", errors.New("clarification lost")
		}
		return payload(Plan{Summary: "Рекомендация", Question: "Подходит 8×8?", Options: []string{"Да", "Нет"}, Tasks: []Assignment{}}), nil
	}})
	spec := seed(Developer, f.agent("Прораб"), f.agent("Кодер"))
	spec.Pipeline = "initial"
	id := f.cmd(Request{Action: "start", Spec: spec})
	j := f.wait(id, "waiting_input")
	if len(j.Options) != 2 {
		t.Fatal(j.Options)
	}
	f.cmd(Request{Action: "answer", ID: id, Version: j.Version, Value: "ДА"})
	j = f.wait(id, "waiting_plan")
	if len(j.Clarifications) != 1 || j.Question != "" || len(j.Tasks) != 2 || calls.Load() != 2 || j.Tasks[1].Agent != spec.Team[1] || j.Tasks[0].allocations() != 1 {
		t.Fatal("did not progress to reviewable plan", j)
	}
	f.close()
	f.open()
	j = f.wait(id, "waiting_plan")
	if len(j.Clarifications) != 1 || j.Clarifications[0].Answer != "ДА" {
		t.Fatal("lost after reload")
	}
}

func TestDeveloperApprovalAndRecovery(t *testing.T) {
	var jobs atomic.Int32
	gate := make(chan struct{})
	f := setup(t, simulation{func(ctx context.Context, c Call) (string, error) {
		switch {
		case strings.Contains(c.System, "Ты Прораб"):
			a := Assignment{ID: "first", Agent: c.Agent.ID, Prompt: "write", Criteria: "valid", Depends: []string{}}
			b := a
			b.ID = "second"
			d := a
			d.ID = "end"
			d.Depends = []string{"first", "second"}
			return payload(Plan{Summary: "plan", Tasks: []Assignment{a, b, d}}), nil
		case strings.Contains(c.System, "Проведи приёмку"):
			if c.Agent.Role != "Ревьюер" || !strings.Contains(c.Prompt, "first.go") {
				return "", denied
			}
			return payload(Review{true, "Product ready"}), nil
		default:
			var req struct {
				Task         Assignment
				Dependencies map[string]Output
			}
			if err := json.Unmarshal([]byte(c.Prompt), &req); err != nil {
				return "", err
			}
			if req.Task.ID == "end" {
				if len(req.Dependencies) != 2 {
					return "", invalid
				}
			} else {
				if jobs.Add(1) == 2 {
					close(gate)
				}
				select {
				case <-ctx.Done():
					return "", ctx.Err()
				case <-gate:
				}
			}
			return payload(Output{Result: "ready", Changes: []Change{{req.Task.ID + ".go", "package demo\n"}}}), nil
		}
	}})
	lead, review := f.agent("lead"), f.agent("Ревьюер")
	spec := seed(Developer, lead, review)
	spec.Pipeline = "initial"
	r := Request{Action: "start", Spec: spec, Key: uuid.NewString()}
	id := f.cmd(r)
	if f.cmd(r) != id {
		t.Fatal("not idempotent")
	}
	j := f.wait(id, "waiting_plan")
	if jobs.Load() != 0 {
		t.Fatal("ran before approval")
	}
	f.close()
	f.open()
	if f.cmd(r) != id {
		t.Fatal("lost receipt")
	}
	f.cmd(Request{Action: "assign", ID: id, Version: j.Version, Task: "first", Value: review})
	if _, err := f.Command(t.Context(), Request{Action: "approve", ID: id, Version: j.Version, Key: uuid.NewString()}); !errors.Is(err, conflict) {
		t.Fatal(err)
	}
	j = f.wait(id, "waiting_plan")
	f.cmd(Request{Action: "approve", ID: id, Version: j.Version})
	j = f.wait(id, "waiting_release")
	if _, err := f.Archive(id); !errors.Is(err, conflict) {
		t.Fatal("early release")
	}
	f.cmd(Request{Action: "approve", ID: id, Version: j.Version})
	data, err := f.Archive(id)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) != 4 {
		t.Fatal("invalid archive", err)
	}
	j = f.wait(id, "completed")
	publish := Request{ID: id, Version: j.Version, Action: "publish", Task: "components", Key: uuid.NewString(), Value: "invented"}
	if _, err = f.Command(t.Context(), publish); err == nil {
		t.Fatal("invented evidence")
	}
	publish.Value = "Product ready"
	f.cmd(publish)
	f.cmd(publish)
	f.close()
	f.open()
	facts, err := f.db.Board(0)
	if err != nil || len(facts) != 1 || facts[0].Fact != publish.Value {
		t.Fatal("board", err)
	}
	if _, err = os.Stat(filepath.Join(f.root, "first.go")); !os.IsNotExist(err) {
		t.Fatal("modified workspace")
	}
}
func TestSchedulingAndScope(t *testing.T) {
	f := setup(t, simulation{func(ctx context.Context, c Call) (string, error) {
		if strings.Contains(c.System, "Ты Прораб") {
			return payload(Plan{Summary: "check", Tasks: []Assignment{{ID: "a", Agent: c.Agent.ID, Prompt: "inspect", Criteria: "test", Depends: []string{}}}}), nil
		}
		if strings.Contains(c.System, "Проведи приёмку") {
			return payload(Review{true, "report"}), nil
		}
		return payload(Output{Result: "checked", Changes: []Change{}}), nil
	}})
	lead := f.agent("operator")
	s := seed(Operator, lead)
	s.Trigger = "event"
	op := f.cmd(Request{Action: "schedule", Spec: s})
	f.close()
	f.open()
	id := f.cmd(Request{Action: "trigger", ID: op, Version: 1, Value: "new event"})
	j := f.wait(id, "completed")
	if j.OperatorID != op || !strings.Contains(j.Spec.Goal, "new event") {
		t.Fatal("lost trigger")
	}
	f.cmd(Request{Action: "pause_operator", ID: op, Version: 2})
	f.cmd(Request{Action: "resume_operator", ID: op, Version: 3})
	f.cmd(Request{Action: "agent", ID: lead, Version: 1, Agent: Agent{Name: "changed", Role: "operator", Model: "local/demo"}})
	if _, err := f.Command(t.Context(), Request{Action: "trigger", ID: op, Version: 4, Key: uuid.NewString()}); !errors.Is(err, denied) {
		t.Fatal("stale pin", err)
	}
	f.cmd(Request{Action: "stop_operator", ID: op, Version: 4})
	s.Trigger = "interval"
	s.Interval = 1
	now := time.Now()
	at, err := next(s, now)
	if err != nil || at.Sub(now) != time.Minute {
		t.Fatal(at, err)
	}
	cloud := f.cmd(Request{Action: "agent", Agent: Agent{Name: "cloud", Role: "owner", Model: "ext/demo"}})
	_, err = f.Command(t.Context(), Request{Key: uuid.NewString(), Action: "start", Spec: seed(Single, cloud)})
	if !errors.Is(err, denied) {
		t.Fatal("cloud permitted by default", err)
	}
}
func TestSinglePauseHistory(t *testing.T) {
	var count atomic.Int32
	start := make(chan struct{})
	f := setup(t, simulation{func(ctx context.Context, c Call) (string, error) {
		switch count.Add(1) {
		case 1:
			close(start)
			<-ctx.Done()
			return "", ctx.Err()
		case 2:
			return "answer", nil
		default:
			if len(c.History) != 2 || c.History[1].Text != "answer" {
				return "", denied
			}
			return "continued", nil
		}
	}})
	s := seed(Single, f.agent("single"))
	id := f.cmd(Request{Action: "start", Spec: s})
	select {
	case <-start:
	case <-time.After(5 * time.Second):
		t.Fatal("not dispatched")
	}
	j := f.wait(id, "running")
	f.cmd(Request{Action: "pause", ID: id, Version: j.Version})
	j = f.wait(id, "paused")
	f.cmd(Request{Action: "resume", ID: id, Version: j.Version})
	j = f.wait(id, "completed")
	if len(j.Tasks[0].Attempts) != 2 {
		t.Fatal("lost attempt")
	}
	s.Parent = id
	if f.wait(f.cmd(Request{Action: "start", Spec: s}), "completed").Report != "continued" {
		t.Fatal("history")
	}
}
func TestGraphAndResourceGuards(t *testing.T) {
	team := map[string]Agent{"a": {ID: "a", Model: "local/demo"}}
	plan := Plan{Summary: "cycle", Tasks: []Assignment{{ID: "one", Agent: "a", Prompt: "go", Criteria: "proof", Depends: []string{"two"}}, {ID: "two", Agent: "a", Prompt: "go", Criteria: "proof", Depends: []string{"one"}}}}
	if validatePlan(plan, team) == nil {
		t.Fatal("accepted cycle")
	}
	for _, p := range []string{"../escape.go", "C:/file.go", "settings.json", "a/.git/x.txt", "credentials.txt", "a\\evil.go"} {
		if safeName(p) {
			t.Fatal(p)
		}
	}
	c := Controller{active: map[string]*lease{"a": {Live: Live{Worker: "desktop", RAM: 3000}}}}
	cat := simulation{}.Catalog(t.Context())
	if c.capacity(Job{ID: "second", Spec: Spec{Parallel: 2}}, Agent{RAM: 1200}, cat.Models[0]) != "ram_unavailable" {
		t.Fatal("overbooked")
	}
	s := seed(Single, "a")
	s.Images = []string{"https://example.com/image.jpg"}
	if _, err := makeJob(s, team, cat, t.TempDir(), "id"); err == nil {
		t.Fatal("remote image accepted")
	}
}

func TestAuthFailureAndReplacement(t *testing.T) {
	f := setup(t, simulation{func(ctx context.Context, in Call) (string, error) { return "", ErrAuth }})
	id := f.cmd(Request{Action: "start", Spec: seed(Single, f.agent("user"))})
	j := f.wait(id, "blocked")
	if j.Reason != "provider_auth" || len(j.Tasks[0].Attempts) != 1 {
		t.Fatal("retried a bad API key")
	}
	f.cmd(Request{Action: "cancel", ID: id, Version: j.Version})
	f.wait(id, "cancelled")
}

func TestRoleRetryAndExplicitResume(t *testing.T) {
	var calls atomic.Int32
	f := setup(t, simulation{func(ctx context.Context, in Call) (string, error) {
		if _, ok := ctx.Deadline(); ok {
			return "", errors.New("unexpected total deadline")
		}
		if calls.Add(1) <= 2 {
			return "", core.ErrStreamIdle
		}
		return "finished", nil
	}})
	limits := core.DefaultRoleLimits()
	limits.Retries = 1
	aid := f.cmd(Request{Action: "agent", Agent: Agent{Name: "Worker", Role: "Worker", Model: "local/demo", Limits: &limits}})
	id := f.cmd(Request{Action: "start", Spec: seed(Single, aid)})
	j := f.wait(id, "blocked")
	if j.Reason != "stream_idle" || len(j.Tasks[0].Attempts) != 2 {
		t.Fatal(j.Reason, j.Tasks[0].Attempts)
	}
	f.cmd(Request{Action: "resume", ID: id, Version: j.Version})
	j = f.wait(id, "completed")
	if len(j.Tasks[0].Attempts) != 3 || j.Report != "finished" {
		t.Fatal("attempt history lost")
	}
}

func TestSourceChangedAndReadOnlyOnboarding(t *testing.T) {
	f := setup(t, simulation{func(ctx context.Context, in Call) (string, error) {
		return payload(Plan{Summary: "read", Tasks: []Assignment{{ID: "read", Prompt: "map", Agent: in.Agent.ID, Criteria: "proof", Depends: []string{}}}}), nil
	}})
	file := filepath.Join(f.root, "README.md")
	if err := os.WriteFile(file, []byte("base"), 0600); err != nil {
		t.Fatal(err)
	}
	s := seed(Developer, f.agent("reader"))
	s.Pipeline = "onboarding"
	s.Paths = []string{"README.md"}
	id := f.cmd(Request{Action: "start", Spec: s})
	j := f.wait(id, "waiting_plan")
	if err := os.WriteFile(file, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Command(t.Context(), Request{Action: "approve", ID: id, Version: j.Version, Key: uuid.NewString()}); !errors.Is(err, foundation.ErrSource) {
		t.Fatal(err)
	}
	if err := validateAnswer(&j, j.task("read"), payload(Output{Result: "ok", Changes: []Change{{"README.md", "override"}}})); err != denied {
		t.Fatal("onboarding accepted write", err)
	}
}
