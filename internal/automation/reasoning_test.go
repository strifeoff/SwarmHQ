package automation

import "testing"

func TestResumeLegacyChatReasoning(t *testing.T) {
	for _, tc := range []struct {
		name, class, binding, role, model, effort string
		match                                     bool
	}{
		{"same LAN worker", "lan", "pin", "Кодер 2", "Strata/demo", "none", true},
		{"loopback", "local", "pin", "Кодер 2", "Strata/demo", "none", true},
		{"unrelated worker", "lan", "pin", "Кодер", "Strata/demo", "none", false},
		{"other model", "lan", "pin", "Кодер 2", "Strata/other", "none", false},
		{"other endpoint", "lan", "new", "Кодер 2", "Strata/demo", "none", false},
		{"cloud", "cloud", "pin", "Кодер 2", "Strata/demo", "none", false},
		{"gateway", "network", "pin", "Кодер 2", "Strata/demo", "none", false},
		{"bad setting", "lan", "pin", "Кодер 2", "Strata/demo", "invalid", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := Agent{ID: "chat-1", Name: "Кодер 2", Model: "Strata/demo", Instructions: "original"}
			j := Job{State: "paused", Team: map[string]Agent{a.ID: a}, Spec: Spec{ChatRoles: []string{"Прораб", a.Name}}, Bindings: map[string]string{a.ID: "pin"},
				Tasks: []Task{
					{Assignment: Assignment{ID: "a", Agent: a.ID}, Kind: "work", State: "done", Result: "kept"},
					{Assignment: Assignment{ID: "c", Agent: a.ID, Depends: []string{"a"}}, Kind: "work", State: "interrupted", Attempts: make([]Attempt, 12)},
				}}
			p := Placement{Class: tc.class, Ref: a.Model, Binding: tc.binding}
			cat := Catalog{Models: []Placement{p}, Roles: []Agent{{Name: tc.role, Model: tc.model, Reasoning: tc.effort, Instructions: "other"}}}
			if err := new(Controller).control(&j, Request{Action: "resume"}); err != nil {
				t.Fatal(err)
			}
			if j.syncReasoning(cat, "") != tc.match {
				t.Fatal("incorrect match")
			}
			if tc.match {
				a.Reasoning = "none"
			}
			if j.Team[a.ID] != a || j.Tasks[0].Result != "kept" || j.Tasks[1].RetryFrom != 12 || j.Tasks[1].State != "ready" {
				t.Fatal("lost progress or changed role", j)
			}
			if buildCall(j, j.Tasks[1], p, cat).Agent.Reasoning != a.Reasoning {
				t.Fatal("stale worker request")
			}
			if tc.match {
				cat.Roles[0].Reasoning = ""
				if !j.syncReasoning(cat, a.Name) || j.Team[a.ID].Reasoning != "" {
					t.Fatal("auto mode was not restored")
				}
			}
		})
	}
}
