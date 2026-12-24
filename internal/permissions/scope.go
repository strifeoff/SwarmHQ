package permissions

// A capability is always scoped to one operation. Grants are minted by
// trusted controllers, never decoded from model output.
type Capability uint32

const (
	ReadEvidence Capability = 1 << iota
	GenerateDraft
	ApplyKnowledge
)

type Scope struct {
	System, Worker, Project, Agent, Task, Tool Capability
}

// DeniedAt returns the first denying layer. Unset layers deny by default.
func (s Scope) DeniedAt(want Capability) string {
	if want == 0 || want & ^(ReadEvidence|GenerateDraft|ApplyKnowledge) != 0 {
		return "system"
	}
	for _, layer := range []struct {
		name  string
		grant Capability
	}{
		{"system", s.System}, {"worker", s.Worker}, {"project", s.Project},
		{"agent", s.Agent}, {"task", s.Task}, {"tool", s.Tool},
	} {
		if layer.grant&want != want {
			return layer.name
		}
	}
	return ""
}
