package main

// This file builds what the interface drives: the slots of the run and the pool
// of tools they draw from. In the chat mode the slots come from the role file:
// every card on the top of the page becomes one slot, the main one receives
// the questions of the user and delegates the work to the others.

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"agentum/internal/agentlog"
	"agentum/internal/core"
	"agentum/internal/orchestr"
	"agentum/internal/providers/resolver"
	"agentum/internal/roles"
	"agentum/internal/tools/builtin"
	"agentum/internal/tools/web"
	"agentum/internal/uiserver"
	"agentum/internal/workspace"
)

const (
	// roleBudget is the token allowance of every role slot of the chat.
	roleBudget = 200000
)

// projectSlots returns the slot specifications of the run: the file given with
// -project, or the role chat built from the role file next to the settings. A
// specification keeps its own slots, as the CLI does.
func projectSlots(projectPath, rolesPath string, settings *resolver.Settings, modelFlag string, pool *core.ToolRegistry) ([]orchestr.SlotSpec, error) {
	if strings.TrimSpace(projectPath) != "" {
		data, err := os.ReadFile(projectPath)
		if err != nil {
			return nil, fmt.Errorf("проект: %w", err)
		}
		spec, err := orchestr.ParseSpec(data)
		if err != nil {
			return nil, fmt.Errorf("проект: %w", err)
		}
		return spec.Slots, nil
	}
	return roleSlots(rolesPath, settings, modelFlag, pool)
}

// buildSlots turns a role document into the slot specifications of the run,
// exactly the way the interface builds them at the start: a role without a
// model is served by the default one, the tools are filtered to the pool the
// run has, and the main role learns the list of the others in its system
// prompt. It writes nothing to the file: applying a team live leaves the role
// file to its caller, and a failed application never changes the file either.
func buildSlots(doc *roles.Doc, settings *resolver.Settings, modelFlag string, pool *core.ToolRegistry) ([]orchestr.SlotSpec, error) {
	needsDefault := false
	for i := range doc.Roles {
		if strings.TrimSpace(doc.Roles[i].Model) == "" {
			needsDefault = true
			break
		}
	}
	var def string
	if needsDefault {
		var err error
		def, err = defaultModel(settings, modelFlag)
		if err != nil {
			return nil, err
		}
		for i := range doc.Roles {
			if strings.TrimSpace(doc.Roles[i].Model) == "" {
				doc.Roles[i].Model = def
			}
		}
	}
	specs := make([]orchestr.SlotSpec, 0, len(doc.Roles))
	mainIndex := -1
	for i, role := range doc.Roles {
		spec := orchestr.SlotSpec{
			Role:         role.Name,
			Model:        role.Model,
			System:       role.System,
			Tools:        availableTools(pool, role.Tools),
			Main:         role.Main,
			BudgetTokens: roleBudget,
			Reasoning:    role.Reasoning,
		}
		if role.Main {
			mainIndex = i
		}
		specs = append(specs, spec)
	}
	if mainIndex >= 0 {
		specs[mainIndex].System = withRoleList(specs[mainIndex].System, doc.Roles, mainIndex)
	}
	return specs, nil
}

// roleSlots builds the slots of the role chat. A role without a model is served
// by the default one — the -model flag, the model of the settings, the first
// model of the first provider — and the substitution is written back, so the
// card shows what actually runs. The tools a role names are filtered to the
// pool the run has: a role asking for a tool the run does not offer simply
// loses it instead of refusing the start. The main role receives the list of
// the other roles in its system prompt, so it knows whom it can delegate to.
func roleSlots(rolesPath string, settings *resolver.Settings, modelFlag string, pool *core.ToolRegistry) ([]orchestr.SlotSpec, error) {
	// A new chat starts with no roles at all: the user adds them from the
	// interface, so the file is never written on their behalf.
	doc, err := roles.Load(rolesPath)
	if err != nil {
		return nil, fmt.Errorf("роли: %w", err)
	}
	// A role that comes without a model needs one picked first, so it is
	// noticed before the substitution below fills it in.
	needsSave := false
	for i := range doc.Roles {
		if strings.TrimSpace(doc.Roles[i].Model) == "" {
			needsSave = true
			break
		}
	}
	specs, err := buildSlots(&doc, settings, modelFlag, pool)
	if err != nil {
		return nil, err
	}
	if needsSave {
		if err := roles.Save(rolesPath, doc); err != nil {
			return nil, fmt.Errorf("роли: %w", err)
		}
	}
	return specs, nil
}

// defaultModel picks the model a role without one is served by: the -model
// flag, the model of the settings, the first model of the first provider, or
// the first provider with the conventional name "main".
func defaultModel(settings *resolver.Settings, modelFlag string) (string, error) {
	if model := strings.TrimSpace(modelFlag); model != "" {
		return model, nil
	}
	if settings != nil {
		if model := strings.TrimSpace(settings.Model()); model != "" {
			return model, nil
		}
		providers := settings.Providers()
		if len(providers) > 0 {
			if len(providers[0].Models) > 0 {
				return providers[0].Name + "/" + providers[0].Models[0], nil
			}
			return providers[0].Name + "/main", nil
		}
	}
	return "", errors.New("нужна модель: добавьте провайдера и модель в настройках интерфейса или задайте -model")
}

// availableTools keeps only the tools the run actually offers.
func availableTools(pool *core.ToolRegistry, names []string) []string {
	if pool == nil || len(names) == 0 {
		return nil
	}
	out := make([]string, 0, len(names))
	for _, name := range names {
		if _, ok := pool.Get(name); ok {
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// withRoleList appends the list of the other roles to the system prompt of the
// main role, so it knows whom it can delegate to and with which tools.
func withRoleList(system string, roles []roles.Role, mainIndex int) string {
	var sb strings.Builder
	sb.WriteString(strings.TrimSpace(system))
	sb.WriteString("\n\nДоступные тебе роли — делегируй им задачи через spawn_task:")
	for i, role := range roles {
		if i == mainIndex {
			continue
		}
		sb.WriteString(fmt.Sprintf("\n- %s (модель %s", role.Name, role.Model))
		if len(role.Tools) > 0 {
			sb.WriteString("; инструменты: " + strings.Join(role.Tools, ", "))
		}
		sb.WriteString(")")
	}
	return sb.String()
}

// toolPool assembles the tools the slots draw from: the ask_user question, the
// internet tools every run carries, the demo echo under -demo-tools, and the
// workspace tools whose commands the approval callback answers. A nil approve
// leaves run_command unable to run anything, and a nil asker leaves ask_user
// unable to ask; the tool stays listed either way, so the role editor does not
// change shape between runs. A non-nil journal receives the diffs of the file
// tools under an empty slot label — the pool is shared by every role.
func toolPool(demo bool, workspaceDir string, approve builtin.Approve, ask *uiserver.Asker, journal *agentlog.Journal) (*core.ToolRegistry, string, error) {
	registry := core.NewToolRegistry()
	// The question needs no workspace either: a role that toggles it on can ask
	// the user from any run.
	if ask != nil {
		if err := registry.Register(builtin.NewAskUser(ask.Ask)); err != nil {
			return nil, "", err
		}
	}
	// The internet tools need no workspace: a role that toggles them on can
	// search and read the web from any run.
	for _, tool := range []core.Tool{web.NewSearch(), web.NewFetch()} {
		if err := registry.Register(tool); err != nil {
			return nil, "", err
		}
	}
	if demo {
		if err := registry.Register(builtin.NewEcho()); err != nil {
			return nil, "", err
		}
	}
	if strings.TrimSpace(workspaceDir) == "" {
		return registry, "", nil
	}
	ws, err := workspace.NewLocalFS(workspaceDir)
	if err != nil {
		return nil, "", fmt.Errorf("рабочая область: %w", err)
	}
	for _, tool := range builtin.NewTools(ws, approve, builtin.WithJournal(journal, "")) {
		if err := registry.Register(tool); err != nil {
			return nil, "", err
		}
	}
	return registry, ws.Root(), nil
}
