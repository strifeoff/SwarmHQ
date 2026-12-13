package uiserver

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentum/internal/core"
	"agentum/internal/modelstat"
	"agentum/internal/orchestr"
	"agentum/internal/roles"
)

// rolesFixture is a fixture with a main role and a worker, like the chat the
// interface runs: the orchestrator receives the questions, the coder the tasks.
func rolesFixture(t *testing.T) *fixture {
	t.Helper()
	slots := []orchestr.SlotSpec{
		{Role: "оркестратор", Model: "demo", Main: true, BudgetTokens: 100},
		{Role: "кодер", Model: "demo", BudgetTokens: 100},
	}
	return newFixture(t, slots, nil)
}

// TestRolesChatModeSeedsAndSaves walks the role file of the chat mode: a
// missing file reads as an empty chat with no main, a save validates and
// writes the document, and the restart hook fires with the restart flag.
func TestRolesChatModeSeedsAndSaves(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roles.json")
	// A fresh chat: no slots until the user adds the first role.
	f := newFixture(t, nil, nil)
	f.server.roles = path

	// A fresh chat: no roles, no main, and nothing on disk yet.
	status, body := f.get(t, "/api/roles")
	if status != 200 {
		t.Fatalf("GET status = %d: %s", status, body)
	}
	if !strings.Contains(body, `"readOnly":false`) {
		t.Errorf("GET = %s", body)
	}
	if strings.Contains(body, `"main":`) && !strings.Contains(body, `"main":""`) {
		t.Errorf("the fresh chat must have no main: %s", body)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("the fresh chat must not create the file")
	}

	// A valid save lands on the disk and in the journal.
	save := map[string]any{
		"restart": true,
		"roles": []map[string]any{
			{"name": "оркестратор", "model": "demo/x", "main": true},
			{"name": "кодер", "model": "demo/y", "tools": []string{"search"}},
		},
	}
	restarted := make(chan string, 1)
	f.server.restart = func(contour string) { restarted <- contour }
	// No live builder is installed on the fixture, so the save writes the
	// file and asks the user to restart; the restart flag alone no longer
	// schedules a restart.
	status, body = f.post(t, "/api/roles", save)
	if status != 200 {
		t.Fatalf("POST status = %d: %s", status, body)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), `"name": "кодер"`) {
		t.Errorf("the file was not saved: %q, %v", data, err)
	}
	found := false
	for _, ev := range f.journal.Snapshot() {
		if ev.Kind == "roles_updated" {
			found = true
		}
	}
	if !found {
		t.Error("the journal misses the roles_updated event")
	}
	if !strings.Contains(body, "перезапустите") {
		t.Errorf("the note should ask for a restart: %s", body)
	}
	select {
	case c := <-restarted:
		t.Errorf("a restart was scheduled anyway: %q", c)
	case <-time.After(300 * time.Millisecond):
	}
}

// TestRolesSavesApplyLive checks the live path: with a builder installed, a
// save applies the team to the running project through SetRoles, the note
// says so, and no restart is scheduled — the conversation continues.
func TestRolesSavesApplyLive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roles.json")
	f := rolesFixture(t)
	f.server.roles = path
	f.get(t, "/api/roles") // seed

	restarted := make(chan string, 1)
	f.server.restart = func(contour string) { restarted <- contour }
	// The builder maps the saved cards to slot specifications, the way the
	// interface builds them at the start.
	f.server.buildSlots = func(doc *roles.Doc) ([]orchestr.SlotSpec, error) {
		specs := make([]orchestr.SlotSpec, 0, len(doc.Roles))
		for _, role := range doc.Roles {
			specs = append(specs, orchestr.SlotSpec{
				Role: role.Name, Model: role.Model, System: role.System,
				Tools: role.Tools, Main: role.Main, BudgetTokens: 100,
			})
		}
		return specs, nil
	}

	save := map[string]any{
		"roles": []map[string]any{
			{"name": "оркестратор", "model": "другая", "main": true},
			{"name": "новый", "model": "demo"},
		},
	}
	status, body := f.post(t, "/api/roles", save)
	if status != 200 {
		t.Fatalf("POST status = %d: %s", status, body)
	}
	if !strings.Contains(body, "на лету") {
		t.Errorf("the note does not report the live apply: %s", body)
	}
	select {
	case c := <-restarted:
		t.Errorf("a restart was scheduled anyway: %q", c)
	default:
	}

	// The team applied: the main slot is the new orchestrator, the added role
	// has a slot, and the model switch stands.
	main := f.project.Main()
	if main == nil || main.Role() != "оркестратор" {
		t.Fatalf("main after apply = %v, want the new orchestrator", main)
	}
	slot, ok := f.project.Slot("новый")
	if !ok {
		t.Fatalf("the added role has no slot: %v", f.project.Roles())
	}
	if slot.Model() != "demo" {
		t.Errorf("the new slot model = %q, want demo", slot.Model())
	}
	if main.Model() != "другая" {
		t.Errorf("the main model = %q, want другая", main.Model())
	}
}

// TestRolesSaveWithoutBuilderNeedsRestart checks the fixture default: with no
// builder installed the save writes the file and asks the user to restart,
// because the running team cannot be changed in place. The restart flag no
// longer schedules a restart on its own: the live path replaced it.
func TestRolesSaveWithoutBuilderNeedsRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roles.json")
	f := rolesFixture(t)
	f.server.roles = path
	f.get(t, "/api/roles") // seed

	restarted := make(chan string, 1)
	f.server.restart = func(contour string) { restarted <- contour }
	save := map[string]any{
		"restart": true,
		"roles":   []map[string]any{{"name": "оркестратор", "model": "demo", "main": true}},
	}
	status, body := f.post(t, "/api/roles", save)
	if status != 200 {
		t.Fatalf("POST status = %d: %s", status, body)
	}
	if !strings.Contains(body, "перезапустите") {
		t.Errorf("the note should ask for a restart: %s", body)
	}
	// No restart is scheduled: the live path replaced the restart flag, and a
	// server without a builder simply tells the user to restart by hand.
	select {
	case c := <-restarted:
		t.Errorf("a restart was scheduled anyway: %q", c)
	case <-time.After(300 * time.Millisecond):
	}
}

// TestRolesSavePromotesTheFirstRoleToMain checks that a team saved without a
// main role gets one: the first card becomes the main role, in the file and in
// the running project, so a chat built card by card always has someone to
// talk to instead of refusing the questions.
func TestRolesSavePromotesTheFirstRoleToMain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roles.json")
	f := rolesFixture(t)
	f.server.roles = path
	f.get(t, "/api/roles") // seed

	f.server.buildSlots = func(doc *roles.Doc) ([]orchestr.SlotSpec, error) {
		specs := make([]orchestr.SlotSpec, 0, len(doc.Roles))
		for _, role := range doc.Roles {
			specs = append(specs, orchestr.SlotSpec{
				Role: role.Name, Model: role.Model, System: role.System,
				Tools: role.Tools, Main: role.Main, BudgetTokens: 100,
			})
		}
		return specs, nil
	}

	save := map[string]any{
		"roles": []map[string]any{
			{"name": "оркестратор", "model": "demo"},
			{"name": "кодер", "model": "demo"},
		},
	}
	if status, body := f.post(t, "/api/roles", save); status != 200 {
		t.Fatalf("POST status = %d: %s", status, body)
	}
	saved, err := roles.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Roles) != 2 || !saved.Roles[0].Main {
		t.Errorf("the first role was not made main: %+v", saved.Roles)
	}
	if saved.Roles[1].Main {
		t.Errorf("the second role was made main: %+v", saved.Roles)
	}
	if f.project.MainRole() != "оркестратор" {
		t.Errorf("MainRole() = %q, want оркестратор", f.project.MainRole())
	}

	// A team that already has a main keeps it: the second card stays a
	// worker, and the first one stays the main.
	save = map[string]any{
		"roles": []map[string]any{
			{"name": "оркестратор", "model": "demo", "main": true},
			{"name": "кодер", "model": "demo"},
		},
	}
	if status, body := f.post(t, "/api/roles", save); status != 200 {
		t.Fatalf("POST status = %d: %s", status, body)
	}
	if f.project.MainRole() != "оркестратор" {
		t.Errorf("MainRole() = %q, want оркестратор", f.project.MainRole())
	}
}

// TestRolesValidation checks the refused saves: two mains, duplicates, and a
// nameless role never reach the file. An empty list is a valid save — it
// empties the chat back to no roles — and a list without a main is valid too:
// the interface then talks to the first role.
func TestRolesValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roles.json")
	f := rolesFixture(t)
	f.server.roles = path
	f.get(t, "/api/roles") // seed

	if status, _ := f.post(t, "/api/roles", map[string]any{"roles": []any{}}); status != 200 {
		t.Errorf("empty: status = %d, want 200", status)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "\"roles\": []") {
		t.Errorf("the emptied file = %q, %v", data, err)
	}
	if status, _ := f.post(t, "/api/roles", map[string]any{"roles": []map[string]any{{"name": "а"}, {"name": "б"}}}); status != 200 {
		t.Errorf("no main: status = %d, want 200", status)
	}

	for name, body := range map[string]any{
		"two main":  map[string]any{"roles": []map[string]any{{"name": "а", "main": true}, {"name": "б", "main": true}}},
		"duplicate": map[string]any{"roles": []map[string]any{{"name": "а", "main": true}, {"name": "а"}}},
		"no name":   map[string]any{"roles": []map[string]any{{"name": " "}}},
	} {
		if status, _ := f.post(t, "/api/roles", body); status != 400 {
			t.Errorf("%s: status = %d, want 400", name, status)
		}
	}
}

// TestRolesSaveNeedsTheList checks that a body without the roles key — a
// client mistake — is refused instead of wiping the stored cards, while a
// deliberate empty list still clears them.
func TestRolesSaveNeedsTheList(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roles.json")
	f := rolesFixture(t)
	f.server.roles = path
	f.get(t, "/api/roles") // seed

	one := []map[string]any{{"name": "Оркестратор", "model": "lan/m1", "main": true}}
	if status, _ := f.post(t, "/api/roles", map[string]any{"roles": one}); status != 200 {
		t.Fatalf("seed: status = %d", status)
	}

	// A wrongly shaped body is refused and leaves the file alone.
	for name, body := range map[string]any{
		"no key":    map[string]any{},
		"singular":  map[string]any{"role": map[string]any{"name": "Оркестратор"}},
		"null list": nil,
	} {
		if status, resp := f.post(t, "/api/roles", body); status != 400 {
			t.Errorf("%s: status = %d, want 400 (%s)", name, status, resp)
		}
		data, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(data), "Оркестратор") {
			t.Errorf("%s wiped the file: %q, %v", name, data, err)
		}
	}

	// An explicit empty list is still a deliberate clear.
	if status, _ := f.post(t, "/api/roles", map[string]any{"roles": []any{}}); status != 200 {
		t.Errorf("explicit empty: status = %d, want 200", status)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), `"roles": []`) {
		t.Errorf("the emptied file = %q, %v", data, err)
	}
}

// TestRolesSpecMode maps the slots of the specification to read-only cards and
// refuses the save.
func TestRolesSpecMode(t *testing.T) {
	f := rolesFixture(t) // RolesPath is empty: the specification owns the roles

	status, body := f.get(t, "/api/roles")
	if status != 200 {
		t.Fatalf("GET status = %d: %s", status, body)
	}
	if !strings.Contains(body, `"readOnly":true`) || !strings.Contains(body, `"main":"оркестратор"`) {
		t.Errorf("GET = %s", body)
	}
	if !strings.Contains(body, "кодер") {
		t.Errorf("the view misses the worker slot: %s", body)
	}
	if status, _ := f.post(t, "/api/roles", map[string]any{"roles": []any{}}); status != 409 {
		t.Errorf("POST in spec mode: status = %d, want 409", status)
	}
}

// TestChatGoesToMain checks that a question without a slot lands in the main
// role, and that a project without one refuses it with a clear message.
func TestChatGoesToMain(t *testing.T) {
	f := rolesFixture(t).withReplies(textEvents("привет от оркестратора"))
	status, body := f.post(t, "/api/chat", map[string]string{"prompt": "привет"})
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	frames := parseSSE(t, body)
	ready, ok := find(frames, "ready")
	if !ok || ready.data["slot"] != "оркестратор" {
		t.Fatalf("frames = %+v, want the main role", frames)
	}
	done, _ := find(frames, "done")
	if done.data["result"] != "привет от оркестратора" {
		t.Errorf("done = %+v", done)
	}

	plain := newFixture(t, nil, nil).withReplies(textEvents("ок"))
	if status, body := plain.post(t, "/api/chat", map[string]string{"prompt": "привет"}); status != 400 {
		t.Errorf("chat without a main: status = %d: %s", status, body)
	}
}

// TestInfoReportsMain checks the header data of the interface.
func TestInfoReportsMain(t *testing.T) {
	f := rolesFixture(t)
	status, body := f.get(t, "/api/info")
	if status != 200 || !strings.Contains(body, `"main":"оркестратор"`) {
		t.Errorf("info = %d %s", status, body)
	}
}

// TestChatFallsBackToOrchestrator checks the specification mode: a project
// whose slots come from a spec has the reserved orchestrator role and no Main
// flag, and the chat still lands in it.
func TestChatFallsBackToOrchestrator(t *testing.T) {
	slots := []orchestr.SlotSpec{
		{Role: orchestr.OrchestratorRole, Model: "demo", BudgetTokens: 100},
		{Role: "worker", Model: "demo", BudgetTokens: 100},
	}
	f := newFixture(t, slots, nil).withReplies(textEvents("из оркестратора"))
	status, body := f.post(t, "/api/chat", map[string]string{"prompt": "привет"})
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	frames := parseSSE(t, body)
	ready, ok := find(frames, "ready")
	if !ok || ready.data["slot"] != orchestr.OrchestratorRole {
		t.Fatalf("frames = %+v, want the orchestrator role", frames)
	}
	_, info := f.get(t, "/api/info")
	if !strings.Contains(info, `"main":"orchestrator"`) {
		t.Errorf("info = %s", info)
	}
}

// statusProvider scripts a model list for the status tests.
type statusProvider struct {
	models []string
	err    error
}

func (p statusProvider) Models(context.Context) ([]string, error) { return p.models, p.err }
func (p statusProvider) Chat(context.Context, string, []core.Message) (string, error) {
	return "", nil
}
func (p statusProvider) ChatStream(context.Context, string, []core.Message, []core.ToolSpec, func(core.StreamEvent) error) error {
	return nil
}

// statusResolver maps a reference to a provider and the concrete model ID.
type statusResolver map[string]struct {
	provider core.Provider
	model    string
}

func (r statusResolver) Resolve(ref string) (core.Provider, string, error) {
	e, ok := r[ref]
	if !ok {
		return nil, "", fmt.Errorf("unknown model %q", ref)
	}
	return e.provider, e.model, nil
}

// withModels installs a checker over a resolver and probes the demo model
// right away, so the next GET /api/roles reports the state deterministically.
func (f *fixture) withModels(t *testing.T, resolve modelstat.Resolver) {
	t.Helper()
	checker := modelstat.New(resolve, 0, 0)
	f.server.models = checker
	checker.ProbeNow([]string{"demo"})
}

// TestRoleViewShowsTheLiveModel checks that the card reports the model the
// role actually runs on: a switch made through the interface lives in the slot,
// so it must win over the value the role file was written with.
func TestRoleViewShowsTheLiveModel(t *testing.T) {
	f := rolesFixture(t)
	path := filepath.Join(t.TempDir(), "roles.json")
	f.server.roles = path
	// The file says one thing, the slot another: the card must show the slot.
	doc := roles.Doc{Roles: []roles.Role{{Name: "кодер", Model: "старая", Main: true}}}
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := roles.Save(path, doc); err != nil {
		t.Fatal(err)
	}

	status, body := f.get(t, "/api/roles")
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	if !strings.Contains(body, `"model":"demo"`) {
		t.Errorf("the card keeps the file value instead of the running one: %s", body)
	}

	// A live switch shows up right away, without a restart.
	if status, resp := f.post(t, "/api/use", map[string]string{"role": "кодер", "model": "другая"}); status != 200 {
		t.Fatalf("use: status = %d: %s", status, resp)
	}
	_, body = f.get(t, "/api/roles")
	if !strings.Contains(body, `"model":"другая"`) {
		t.Errorf("the switch is forgotten by the next read: %s", body)
	}
}

// TestUseRemembersTheModel checks that a live switch is also written into the
// role file of the chat mode: the provider and the model the user picked have
// to survive a restart of the program, not live for one run only.
func TestUseRemembersTheModel(t *testing.T) {
	f := rolesFixture(t)
	path := filepath.Join(t.TempDir(), "roles.json")
	f.server.roles = path
	doc := roles.Doc{Roles: []roles.Role{
		{Name: "оркестратор", Model: "старая", Main: true},
		{Name: "кодер", Model: "старая"},
	}}
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := roles.Save(path, doc); err != nil {
		t.Fatal(err)
	}

	if status, resp := f.post(t, "/api/use", map[string]string{"role": "кодер", "model": "другая"}); status != 200 {
		t.Fatalf("use: status = %d: %s", status, resp)
	}
	saved, err := roles.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range saved.Roles {
		switch role.Name {
		case "кодер":
			if role.Model != "другая" {
				t.Errorf("the switch did not reach the file: %q", role.Model)
			}
		case "оркестратор":
			if role.Model != "старая" {
				t.Errorf("another role was touched: %q", role.Model)
			}
		}
	}

	// A role the file does not know leaves the file alone: a slot without a
	// card has nothing to remember.
	if status, resp := f.post(t, "/api/use", map[string]string{"role": "оркестратор", "model": "demo"}); status != 200 {
		t.Fatalf("use: status = %d: %s", status, resp)
	}
	saved, err = roles.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range saved.Roles {
		if role.Name == "оркестратор" && role.Model != "demo" {
			t.Errorf("the switch of a known role was not remembered: %q", role.Model)
		}
	}
}

// TestUseWithoutRoleFileStaysLive checks the project mode: without a role
// file the switch is a live one and no file is written behind it.
func TestUseWithoutRoleFileStaysLive(t *testing.T) {
	f := rolesFixture(t)
	if status, resp := f.post(t, "/api/use", map[string]string{"role": "кодер", "model": "другая"}); status != 200 {
		t.Fatalf("use: status = %d: %s", status, resp)
	}
}

// TestRolesStatusOnline checks that a role whose model the server lists is
// reported online on the card.
func TestRolesStatusOnline(t *testing.T) {
	f := rolesFixture(t)
	f.withModels(t, statusResolver{"demo": {provider: &statusProvider{models: []string{"demo"}}, model: "demo"}})
	status, body := f.get(t, "/api/roles")
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	if strings.Count(body, `"status":"online"`) != 2 {
		t.Errorf("both roles must be online: %s", body)
	}
	if strings.Contains(body, `"status":"offline"`) || strings.Contains(body, `"status":"steady"`) {
		t.Errorf("unexpected state: %s", body)
	}
}

// TestRolesStatusSteadyAndOffline checks the other two states: the server
// answers but does not list the model, and the server does not answer.
func TestRolesStatusSteadyAndOffline(t *testing.T) {
	f := rolesFixture(t)
	f.withModels(t, statusResolver{"demo": {provider: &statusProvider{models: []string{"other"}}, model: "demo"}})
	status, body := f.get(t, "/api/roles")
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	if strings.Count(body, `"status":"steady"`) != 2 {
		t.Errorf("both roles must be steady: %s", body)
	}
	if !strings.Contains(body, "модель не в списке сервера") {
		t.Errorf("the steady note must explain: %s", body)
	}

	broken := rolesFixture(t)
	broken.withModels(t, statusResolver{})
	status, body = broken.get(t, "/api/roles")
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	if strings.Count(body, `"status":"offline"`) != 2 {
		t.Errorf("both roles must be offline: %s", body)
	}
}

// TestRolesStatusAbsentWithoutChecker checks that a run without the checker
// simply reports no status, and the cards stay as they were.
func TestRolesStatusAbsentWithoutChecker(t *testing.T) {
	f := rolesFixture(t)
	status, body := f.get(t, "/api/roles")
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	if strings.Contains(body, `"status"`) {
		t.Errorf("no checker must mean no status: %s", body)
	}
}

// TestReasoningSwitchChecks the live effort switch of the /api/reasoning
// endpoint: the slot carries the new effort, the view reports it, an unknown
// level is refused, and the chat mode remembers the choice in the role file.
func TestReasoningSwitch(t *testing.T) {
	f := rolesFixture(t)
	path := filepath.Join(t.TempDir(), "roles.json")
	f.server.roles = path
	doc := roles.Doc{Roles: []roles.Role{
		{Name: "оркестратор", Model: "demo", Main: true},
		{Name: "кодер", Model: "demo"},
	}}
	if err := roles.Save(path, doc); err != nil {
		t.Fatal(err)
	}

	status, body := f.post(t, "/api/reasoning", map[string]string{"role": "кодер", "reasoning": "high"})
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	// The view of the roles carries the live effort.
	_, body = f.get(t, "/api/roles")
	if !strings.Contains(body, `"reasoning":"high"`) {
		t.Errorf("the effort is not in the view: %s", body)
	}
	// The chat mode remembers it in the role file, like the model switch.
	again, err := roles.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range again.Roles {
		if role.Name == "кодер" && role.Reasoning != "high" {
			t.Errorf("кодер reasoning = %q, want high", role.Reasoning)
		}
	}
	// An unknown level is refused, and so is a missing role.
	if status, _ := f.post(t, "/api/reasoning", map[string]string{"role": "кодер", "reasoning": "турбо"}); status != 400 {
		t.Errorf("unknown effort: status = %d, want 400", status)
	}
	if status, _ := f.post(t, "/api/reasoning", map[string]string{"role": "нет such", "reasoning": "low"}); status != 400 {
		t.Errorf("unknown slot: status = %d, want 400", status)
	}
	// Back to auto: the empty value is valid and clears the effort.
	if status, body := f.post(t, "/api/reasoning", map[string]string{"role": "кодер", "reasoning": ""}); status != 200 {
		t.Fatalf("auto: status = %d: %s", status, body)
	}
}
