package orchestr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"agentum/internal/agentlog"
	"agentum/internal/core"
	"agentum/internal/policy"
)

// checkPolicy verifies one provider against the data policy of the project and
// records a policy_denied event when it refuses. A project built without a
// policy allows everything and records nothing.
func (p *Project) checkPolicy(slot string, info policy.ProviderInfo) error {
	if p.policy == nil {
		return nil
	}
	if err := p.policy.CheckProvider(info); err != nil {
		p.journal.Record(slot, agentlog.KindPolicyDenied, map[string]string{
			"tool_or_provider": info.Name,
			"reason":           err.Error(),
		})
		return err
	}
	return nil
}

// checkSlot verifies the provider that serves the current model of the slot.
// Every outgoing action of a slot passes through it: model requests, fallbacks,
// collected results, and model listings.
func (p *Project) checkSlot(slot *Slot) error {
	if p.policy == nil {
		return nil
	}
	info, err := p.provider.ProviderFor(slot.currentModel())
	if err != nil {
		return err
	}
	return p.checkPolicy(slot.role, info)
}

// fallbackCheck builds the gate the provider router consults before a
// fallback: the policy is checked again for the provider the fallback would
// use, and a refusal is recorded with the role of the slot that owns the
// request.
func (p *Project) fallbackCheck(role string) policy.FallbackCheck {
	return func(info policy.ProviderInfo) error {
		return p.checkPolicy(role, info)
	}
}

// checkDelegatedPolicy verifies that a policy handed to spawn_task does not
// widen the policy of the project: a worker inherits the policy of the project
// that spawned it and may only narrow it.
func (p *Project) checkDelegatedPolicy(child *policy.DataPolicy) error {
	if p.policy == nil || child == nil {
		return nil
	}
	resolved, err := child.Resolve(p.policy.Providers())
	if err != nil {
		return err
	}
	return p.policy.Subsumes(resolved)
}

// policyTool refuses a tool the data policy of the project forbids, before the
// tool touches the network. The refusal is recorded as a policy_denied event.
type policyTool struct {
	core.Tool
	slot   *Slot
	reason string
}

// Run records the refusal and reports it; the wrapped tool never runs.
func (t *policyTool) Run(context.Context, json.RawMessage) (string, error) {
	t.slot.journal.Record(t.slot.role, agentlog.KindPolicyDenied, map[string]string{
		"tool_or_provider": t.Tool.Name(),
		"reason":           t.reason,
	})
	return "", errors.New(t.reason)
}

// wrapInternet guards one tool of a slot: a tool that can reach the internet
// is refused before it runs when the policy of the project closes that door.
// The guard applies no matter who calls the tool — the model of the slot
// itself or a delegated task running in it.
func (p *Project) wrapInternet(slot *Slot, name string, tool core.Tool) core.Tool {
	if p.policy == nil || p.policy.AllowsInternetTool() {
		return tool
	}
	internet, ok := tool.(core.InternetTooler)
	if !ok || !internet.Internet() {
		return tool
	}
	return &policyTool{
		Tool:   tool,
		slot:   slot,
		reason: fmt.Sprintf("инструмент %s запрещён политикой данных проекта: интернет-доступ закрыт", name),
	}
}
