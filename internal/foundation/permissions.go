package foundation

import (
	"slices"

	"agentum/internal/permissions"
)

// knowledgeAccess is the complete grant set for this workflow. The model
// adapter exposes only loopback placements allowed by the project policy.
func knowledgeAccess(g Generator, r Run, op permissions.Capability, confirmed bool) error {
	const all = permissions.ReadEvidence | permissions.GenerateDraft | permissions.ApplyKnowledge
	s := permissions.Scope{
		System:  all,
		Worker:  permissions.ReadEvidence | permissions.ApplyKnowledge,
		Project: permissions.ReadEvidence | permissions.ApplyKnowledge,
		Agent:   permissions.ReadEvidence | permissions.GenerateDraft,
		Tool:    op,
	}
	if !slices.Contains(sources, r.Input.Source) {
		s.Tool = 0
	}
	if r.Pipeline == Pipeline {
		switch r.State {
		case "", Failed:
			s.Task = permissions.ReadEvidence
		case Running:
			s.Task = permissions.GenerateDraft
		case Waiting:
			s.Task = permissions.ReadEvidence | permissions.ApplyKnowledge
		}
	}
	if confirmed && r.State == Waiting {
		s.Agent = permissions.ReadEvidence | permissions.ApplyKnowledge
	}
	if op == permissions.GenerateDraft && r.Input.Manual == nil && g != nil && slices.Contains(g.Models(), r.Input.Model) {
		s.Worker |= permissions.GenerateDraft
		s.Project |= permissions.GenerateDraft
	}
	if s.DeniedAt(op) != "" {
		return ErrDenied
	}
	return nil
}
