package permissions

import "testing"

func TestScopeFailsClosed(t *testing.T) {
	const all = ReadEvidence | GenerateDraft | ApplyKnowledge
	s := Scope{all, all, all, all, all, all}
	if s.DeniedAt(all) != "" || s.DeniedAt(0) == "" || s.DeniedAt(128) == "" {
		t.Fatal("invalid capability evaluation")
	}
	for name, p := range map[string]*Capability{"system": &s.System, "worker": &s.Worker, "project": &s.Project, "agent": &s.Agent, "task": &s.Task, "tool": &s.Tool} {
		*p = ReadEvidence
		if s.DeniedAt(ApplyKnowledge) != name || s.DeniedAt(ReadEvidence) != "" {
			t.Error(name)
		}
		*p = all
	}
}
