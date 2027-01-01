package automation

import (
	"agentum/internal/devloop"
	"encoding/json"
	"github.com/google/uuid"
	"strings"
	"testing"
)

func TestLearningAndPortableLibrary(t *testing.T) {
	f := setup(t, simulation{})
	get := func(r LibraryRequest) any {
		t.Helper()
		x, e := f.Library(r)
		if e != nil {
			t.Fatal(r.Action, e)
		}
		return x
	}
	j := devFixture()
	j.ID = uuid.NewString()
	j.State = "completed"
	j.Spec.Goal = "Проверить сборку\nпроекта"
	j.Development = &Development{Runs: []Trial{
		{Result: devloop.Result{Steps: []devloop.Step{{Name: "npm run build", Status: "failed"}}}},
		{Result: devloop.Result{Passed: true, Steps: []devloop.Step{{Name: "npm run test", Status: "passed"}}}},
	}}
	f.mu.Lock()
	err := f.save(&j, "library.fixture")
	f.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	v := get(LibraryRequest{Action: "list"}).(LibraryView)
	if len(v.Entries) != 1 || v.Repaired != 1 || v.Entries[0].State != "pending" || len(f.Route(j.Spec.Goal, "new").Recall) != 0 {
		t.Fatal(v)
	}
	skill := get(LibraryRequest{Action: "approve", ID: v.Entries[0].ID, Version: 1}).(Entry)
	packet := get(LibraryRequest{Action: "export", ID: skill.ID, Version: 2}).(Packet)
	f.close()
	f.open()
	refs := f.Route(j.Spec.Goal, "new").Recall
	if len(refs) != 1 {
		t.Fatal(refs)
	}
	j.Spec.Recall = refs
	if err := f.bindLibrary(&j); err != nil {
		t.Fatal(err)
	}
	call := Call{Prompt: `{"goal":"test"}`}
	j.augment(&call, Task{Kind: "work"})
	if !json.Valid([]byte(call.Prompt)) || !strings.Contains(call.Prompt, "npm run test") {
		t.Fatal(call.Prompt)
	}
	get(LibraryRequest{Action: "disable", ID: skill.ID, Version: 2})
	if f.bindLibrary(&j) == nil {
		t.Fatal("stale authorization")
	}
	other := setup(t, simulation{})
	if len(other.Route(j.Spec.Goal, "new").Recall) != 0 {
		t.Fatal("project leak")
	}
	x, e := other.Library(LibraryRequest{Action: "import", Package: packet})
	if e != nil || x.(Entry).State != "pending" {
		t.Fatal(x, e)
	}
	packet.Item.Body += "changed"
	if _, e := other.Library(LibraryRequest{Action: "import", Package: packet}); e == nil {
		t.Fatal("changed package")
	}
	mem := get(LibraryRequest{Action: "save", Item: Template{Kind: "memory", Title: "Fact", Role: "coder", Body: "Use JS"}}).(Entry)
	get(LibraryRequest{Action: "approve", ID: mem.ID, Version: 1})
	if _, e := f.Library(LibraryRequest{Action: "export", ID: mem.ID, Version: 2}); e == nil {
		t.Fatal("memory export")
	}
	if validTemplate(Template{Kind: "role", Title: "test", Body: "password = example"}) {
		t.Fatal("secret export")
	}
	j.Team = map[string]Agent{"coder": {Name: "coder"}}
	j.Resources = []Template{mem.Template}
	if j.contextFor(Task{}, Placement{}) != "" || j.contextFor(Task{Assignment: Assignment{Agent: "coder"}}, Placement{}) == "" {
		t.Fatal("role scope")
	}
}
func TestCompactReference(t *testing.T) {
	file := strings.Repeat("text\n", 3000) + "needle"
	j := Job{Spec: Spec{Goal: "needle"}}
	files := map[string]string{"app.js": file}
	c := Call{Files: files, Prompt: payload(map[string]any{"sources": files}), Placement: Placement{Window: 2000}}
	for i := 0; i < 20; i++ {
		c.History = append(c.History, Turn{"user", strings.Repeat("x", 700)}, Turn{"assistant", "end"})
	}
	j.augment(&c, Task{Kind: "single"})
	if !json.Valid([]byte(c.Prompt)) || strings.Contains(c.Prompt, "sources") || !strings.Contains(c.Prompt, "needle") || len(c.History) != 4 || c.Files["app.js"] != file {
		t.Fatal(len(c.Prompt), len(c.History))
	}
}
func TestBackgroundRolePins(t *testing.T) {
	cat := simulation{}.Catalog(t.Context())
	cat.Roles = []Agent{{Name: "lead", Model: "local/demo"}}
	c := Controller{root: t.TempDir()}
	r := Request{Action: "schedule", Spec: Spec{Mode: Single, Parallel: 1, ChatRoles: []string{"lead"}, Goal: "test", Strategy: "automatic", Trigger: "interval", Interval: 10}}
	s, _, e := c.operatorCommand("bg", r, cat)
	if e != nil {
		t.Fatal(e)
	}
	c.schedules = map[string]Schedule{"bg": s}
	trigger := Request{Action: "trigger", Version: s.Version}
	_, j, e := c.operatorCommand("bg", trigger, cat)
	if e != nil || j.OperatorID != "bg" || len(j.Tasks) != 1 || j.Tasks[0].Kind != "single" {
		t.Fatal(j.ID, e)
	}
	cat.Roles[0].Instructions = "changed"
	if _, _, e := c.operatorCommand("bg", trigger, cat); e == nil {
		t.Fatal("unapproved changed role")
	}
	r.Spec.Desktop = true
	if _, _, e := c.operatorCommand("other", r, cat); e == nil {
		t.Fatal("desktop grant")
	}
}
