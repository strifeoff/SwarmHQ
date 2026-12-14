package orchestr

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"agentum/internal/core"
	"agentum/internal/policy"
)

// OrchestratorRole is the reserved role of the slot that delegates work: it
// receives the task tools, and its answers are the ones streamed to the user.
const OrchestratorRole = "orchestrator"

// The workspaces a slot can name.
const (
	// WorkspaceLocal is a directory on this machine; it is the default.
	WorkspaceLocal = "local"
	// WorkspaceSSH is a project tree on a remote host, reached over SSH.
	WorkspaceSSH = "ssh"
)

// WorkspaceSpec names the workspace one slot works in: a directory on this
// machine, or a project tree on a remote host. A specification without the
// field is the local workspace of the run.
type WorkspaceSpec struct {
	// Type is "local" (the default) or "ssh".
	Type string `json:"type"`
	// Host is "user@host", "host", or "host:port"; only for type "ssh".
	Host string `json:"host"`
	// User is the SSH account, when Host does not carry one; only for "ssh".
	User string `json:"user"`
	// KeyPath names the private key file; "agent", the default, uses the ssh
	// agent. Only for type "ssh": a password is never read from a file.
	KeyPath string `json:"keyPath"`
	// Root is the project directory: a local directory for type "local", a
	// remote one for type "ssh". Empty means the workspace of the run, or the
	// home directory of the account for "ssh".
	Root string `json:"root"`
	// ConnectTimeoutSeconds bounds the SSH connection; 0 uses the default.
	ConnectTimeoutSeconds int `json:"connectTimeoutSeconds"`
}

// Kind returns the workspace type, "local" when the specification names none.
func (w WorkspaceSpec) Kind() string {
	if strings.TrimSpace(w.Type) == "" {
		return WorkspaceLocal
	}
	return strings.TrimSpace(w.Type)
}

// IsSSH reports whether the slot names a workspace on a remote host.
func (w WorkspaceSpec) IsSSH() bool { return w.Kind() == WorkspaceSSH }

// UsesRunWorkspace reports whether the slot takes the workspace of the run: the
// local type with no directory and no connection setting of its own.
func (w WorkspaceSpec) UsesRunWorkspace() bool {
	return w.Kind() == WorkspaceLocal &&
		strings.TrimSpace(w.Root) == "" &&
		strings.TrimSpace(w.Host) == "" &&
		strings.TrimSpace(w.User) == "" &&
		strings.TrimSpace(w.KeyPath) == "" &&
		w.ConnectTimeoutSeconds == 0
}

// String renders the workspace the way /slots and /connect report it.
func (w WorkspaceSpec) String() string {
	switch w.Kind() {
	case WorkspaceSSH:
		host := strings.TrimSpace(w.Host)
		if host == "" {
			return WorkspaceSSH
		}
		// A user given separately is put in front of the host, unless the host
		// already carries one.
		if user := strings.TrimSpace(w.User); user != "" && !strings.Contains(host, "@") {
			host = user + "@" + host
		}
		return WorkspaceSSH + " " + host
	case WorkspaceLocal:
		if root := strings.TrimSpace(w.Root); root != "" {
			return WorkspaceLocal + " " + root
		}
		return WorkspaceLocal
	default:
		return w.Kind()
	}
}

// validate checks one workspace specification. Every message names the field it
// is about, so the CLI can show it as is.
func (w WorkspaceSpec) validate() error {
	switch kind := w.Kind(); kind {
	case WorkspaceLocal:
		switch {
		case strings.TrimSpace(w.Host) != "":
			return errors.New(`workspace type "local" does not take host`)
		case strings.TrimSpace(w.User) != "":
			return errors.New(`workspace type "local" does not take user`)
		case strings.TrimSpace(w.KeyPath) != "":
			return errors.New(`workspace type "local" does not take keyPath`)
		case w.ConnectTimeoutSeconds != 0:
			return errors.New(`workspace type "local" does not take connectTimeoutSeconds`)
		}
	case WorkspaceSSH:
		host := strings.TrimSpace(w.Host)
		if host == "" {
			return errors.New(`workspace type "ssh" needs host`)
		}
		if strings.ContainsAny(host, " \t\r\n") || strings.ContainsRune(host, 0) {
			return fmt.Errorf("host %q is not one address", host)
		}
		if strings.ContainsAny(w.User, " \t\r\n") {
			return fmt.Errorf("user %q is not one name", w.User)
		}
		if w.ConnectTimeoutSeconds < 0 {
			return errors.New("connectTimeoutSeconds must not be negative")
		}
	default:
		return fmt.Errorf("unknown workspace type %q: want %q or %q", w.Type, WorkspaceLocal, WorkspaceSSH)
	}
	return nil
}

// SlotSpec is one slot of the project specification.
type SlotSpec struct {
	// Limits is provided by the desktop role editor. Explicit project specifications keep their own budgets.
	Limits *core.RoleLimits `json:"-"`
	// Role names the slot; "orchestrator" is reserved for the delegating slot.
	Role string `json:"role"`
	// Main marks the slot as the main role of the project: it receives the
	// questions of the user and delegates the work through the task tools,
	// like the reserved "orchestrator" role does. Exactly one slot of a
	// project may be main.
	Main bool `json:"main,omitempty"`
	// Model is a model reference like "lan/qwen3", routed by the provider
	// registry of the project.
	Model string `json:"model"`
	// System is the system prompt prepended to every request of the slot.
	System string `json:"system"`
	// Tools names the pool tools the slot may use; the orchestrator slot
	// always also gets the task tools.
	Tools []string `json:"tools"`
	// BudgetTokens is the token allowance of the slot. The slot stops with a
	// clear error once the accounting reaches it.
	BudgetTokens int `json:"budgetTokens"`
	// Workspace names where the file tools of the slot act: a local directory
	// or a project tree on a remote host. Absent means the workspace of the run.
	Workspace WorkspaceSpec `json:"workspace"`
	// Reasoning is the reasoning effort the slot asks of its model: "",
	// "minimal", "low", "medium", or "high". It switches in place, like the
	// model does.
	Reasoning string `json:"reasoning,omitempty"`
}

// Spec is the parsed project specification: the slots of one project and the
// data policy that governs every outgoing action of all of them.
type Spec struct {
	Slots []SlotSpec `json:"slots"`
	// DataPolicy is the data flow policy of the project. Absent means the
	// strictest policy: only providers whose endpoint stays local, and no
	// internet tools. It is resolved against the configured providers before
	// the project starts; see the policy package.
	DataPolicy *policy.DataPolicy `json:"data_policy,omitempty"`
	// SelfDev marks a specification whose slots edit the repository they run
	// in. The guard of the selfdev package then refuses -yes and a workspace
	// that is not a git repository.
	SelfDev bool `json:"self_dev,omitempty"`
}

// ParseSpec decodes and validates a project specification. Every error names
// the slot it concerns, so the CLI can show it as is.
func ParseSpec(data []byte) (*Spec, error) {
	var spec Spec
	if err := json.Unmarshal(data, &spec); err != nil {
		return nil, fmt.Errorf("orchestr: decode project spec: %w", err)
	}
	if len(spec.Slots) == 0 {
		return nil, errors.New("orchestr: project needs at least one slot")
	}
	if err := spec.DataPolicy.Validate(); err != nil {
		return nil, fmt.Errorf("orchestr: %w", err)
	}
	seen := make(map[string]bool, len(spec.Slots))
	for i, slot := range spec.Slots {
		switch {
		case strings.TrimSpace(slot.Role) == "":
			return nil, fmt.Errorf("orchestr: slot #%d: role is required", i+1)
		case seen[slot.Role]:
			return nil, fmt.Errorf("orchestr: duplicate slot role %q", slot.Role)
		case slot.BudgetTokens <= 0:
			return nil, fmt.Errorf("orchestr: slot %q: budgetTokens must be positive", slot.Role)
		case strings.TrimSpace(slot.Model) == "":
			return nil, fmt.Errorf("orchestr: slot %q: model is required", slot.Role)
		}
		seen[slot.Role] = true
		if err := slot.Workspace.validate(); err != nil {
			return nil, fmt.Errorf("orchestr: slot %q: %w", slot.Role, err)
		}
		// An absent type is the local one, so every slot carries it afterwards.
		slot.Workspace.Type = slot.Workspace.Kind()
		for _, tool := range slot.Tools {
			if strings.TrimSpace(tool) == "" {
				return nil, fmt.Errorf("orchestr: slot %q: empty tool name", slot.Role)
			}
		}
	}
	return &spec, nil
}
