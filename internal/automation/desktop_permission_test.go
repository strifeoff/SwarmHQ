package automation

import "testing"

func TestDesktopPermissionUpgrade(t *testing.T) {
	a := Agent{ID: "chat-0", Name: "Кодер 2", Model: "local/demo"}
	cat := Catalog{Roles: []Agent{a}, Models: []Placement{{Ref: a.Model, Binding: "pin", Class: "local"}}}
	j, err := makeJob(Spec{Goal: "Проверь окно", Lead: a.ID, Team: []string{a.ID}, Mode: Single, Parallel: 1, Strategy: "assisted", ChatRoles: []string{a.Name}, Direct: &Direction{}}, map[string]Agent{a.ID: a}, cat, t.TempDir(), "existing")
	if err != nil {
		t.Fatal(err)
	}
	j.Tasks[0].Kind = "direct"
	j.Tasks[0].State = "done"
	j.Stage = "directed"
	j.State = "completed"
	j.Version = 7
	j.Decision = &Directive{Action: "request_permission", Text: "Подтвердите, что разрешаете управление ПК."}
	j.History = []Turn{{"user", "Запомни контекст"}, {"assistant", "ОК"}}
	r := Request{Action: "allow_desktop", ID: j.ID, Version: 7, Targets: map[string]string{a.Name: "pin"}, Spec: Spec{ChatRoles: []string{a.Name}, RoleGrant: "grant", Desktop: true, DesktopRole: a.ID, Goal: "подмена"}}
	deny := Request{Action: "deny_desktop", ID: j.ID, Version: 7}
	for _, change := range []func(*Job){
		func(prev *Job) { prev.Version++ },
		func(prev *Job) { prev.Bindings[a.ID] = "changed" },
		func(prev *Job) { prev.Decision.Action = "reply" },
		func(prev *Job) { prev.Decision.Permission = "other" },
		func(prev *Job) { prev.Decision.Text = "Нужен доступ к сети" },
		func(prev *Job) { prev.Spec.Direct.Capabilities = []string{"attachments"} },
	} {
		prev := clone(j)
		change(&prev)
		if prev.decideDesktop(r, cat) == nil {
			t.Fatal("unsafe approval")
		}
	}
	rejected := clone(j)
	if err := rejected.decideDesktop(deny, cat); err != nil || rejected.State != "cancelled" || rejected.Spec.Desktop || rejected.decideDesktop(r, cat) == nil {
		t.Fatal("decline", err)
	}
	if err := j.decideDesktop(r, cat); err != nil {
		t.Fatal(err)
	}
	if j.ID != "existing" || j.Version != 8 || j.Spec.Goal != "Проверь окно" || len(j.History) != 2 || j.Spec.Direct != nil || j.Decision != nil || j.State != "running" || len(j.Tasks) != 2 || j.Tasks[1].Kind != "single" || j.Tasks[1].Agent != a.ID || j.Spec.RoleGrant != "grant" {
		t.Fatal("incorrect continuation", j)
	}
	if j.decideDesktop(r, cat) == nil || j.decideDesktop(deny, cat) == nil {
		t.Fatal("permission reused")
	}
}

func TestDesktopAlreadySelected(t *testing.T) {
	j := Job{Spec: Spec{Direct: &Direction{Capabilities: []string{"desktop"}}}}
	if err := j.finishDirection(&Task{}, `{"action":"request_permission","permission":"desktop","text":"Нужен доступ"}`); err != nil || j.Decision.Action != "use_tools" || j.Spec.Desktop || j.Spec.RoleGrant != "" {
		t.Fatal("expected ordinary consent flow", err)
	}
}
