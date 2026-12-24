package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"sync"
)

// Tool is one action the model may request. Name is the identifier the model
// repeats when calling the tool and must be stable across turns. Parameters is
// a JSON Schema object describing the arguments Run accepts.
type Tool interface {
	Name() string
	Description() string
	Parameters() map[string]any
	Run(ctx context.Context, args json.RawMessage) (string, error)
}

// InternetTooler is implemented by tools that can open a network connection
// outside this machine, like a browser or an external API client. Before such
// a tool runs, the data policy of a project checks whether internet tools are
// allowed at all; a refusal happens before the tool touches the network.
type InternetTooler interface {
	// Internet reports whether the tool may reach the internet.
	Internet() bool
}

// ToolSpec is the wire description of a tool, sent with a chat request.
type ToolSpec struct {
	Type     string       `json:"type"`
	Function FunctionSpec `json:"function"`
}

// FunctionSpec describes one callable function inside ToolSpec.
type FunctionSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// Spec describes a tool for the wire.
func Spec(t Tool) ToolSpec {
	return ToolSpec{
		Type:     "function",
		Function: FunctionSpec{Name: t.Name(), Description: t.Description(), Parameters: t.Parameters()},
	}
}

// namePattern accepts the identifiers OpenAI-compatible APIs allow in a
// function name: letters, digits, underscore and hyphen, up to 64 characters.
var namePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ToolRegistry holds the tools available to a session, keyed by name. The zero
// value is not usable; call NewToolRegistry. A nil *ToolRegistry is safe to use
// and behaves like an empty registry.
type ToolRegistry struct {
	mu    sync.RWMutex
	tools map[string]Tool
}

// NewToolRegistry returns an empty registry.
func NewToolRegistry() *ToolRegistry { return &ToolRegistry{tools: make(map[string]Tool)} }

// Register adds a tool. It fails for a nil tool, an invalid name, and a name
// that is already registered.
func (r *ToolRegistry) Register(t Tool) error {
	if t == nil {
		return errors.New("core: tool is nil")
	}
	if !namePattern.MatchString(t.Name()) {
		return fmt.Errorf("core: invalid tool name %q", t.Name())
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tools == nil {
		r.tools = make(map[string]Tool)
	}
	if _, dup := r.tools[t.Name()]; dup {
		return fmt.Errorf("core: tool %q is already registered", t.Name())
	}
	r.tools[t.Name()] = t
	return nil
}

// Get returns the tool registered under name.
func (r *ToolRegistry) Get(name string) (Tool, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

// Subset returns a new registry holding the named tools of this one, in the
// order given. It fails when a name is repeated or is not registered; a nil
// registry simply knows no tools.
func (r *ToolRegistry) Subset(names []string) (*ToolRegistry, error) {
	out := NewToolRegistry()
	for _, name := range names {
		t, ok := r.Get(name)
		if !ok {
			return nil, fmt.Errorf("core: unknown tool %q", name)
		}
		if err := out.Register(t); err != nil {
			return nil, fmt.Errorf("core: tool subset: %w", err)
		}
	}
	return out, nil
}

// Len returns the number of registered tools.
func (r *ToolRegistry) Len() int {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.tools)
}

// Names returns the registered tool names in sorted order.
func (r *ToolRegistry) Names() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	names := make([]string, 0, len(r.tools))
	for name := range r.tools {
		names = append(names, name)
	}
	r.mu.RUnlock()
	sort.Strings(names)
	return names
}

// Specs returns the wire descriptions of all registered tools, sorted by name
// so that requests stay reproducible.
func (r *ToolRegistry) Specs() []ToolSpec {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	specs := make([]ToolSpec, 0, len(r.tools))
	for _, name := range r.Names() {
		specs = append(specs, Spec(r.tools[name]))
	}
	r.mu.RUnlock()
	return specs
}

// Run executes the tool named by call and returns its output. Arguments are
// passed to the tool exactly as the model produced them, except that empty
// arguments are normalized to an empty JSON object. A missing tool, invalid
// arguments, or a failing tool is reported as an error.
func (r *ToolRegistry) Run(ctx context.Context, call ToolCall) (string, error) {
	if r == nil {
		return "", errors.New("core: tool registry is nil")
	}
	if call.Name == "" {
		return "", errors.New("core: tool call has no name")
	}
	t, ok := r.Get(call.Name)
	if !ok {
		return "", fmt.Errorf("core: unknown tool %q", call.Name)
	}
	args, err := objectArgs(call.Arguments)
	if err != nil {
		return "", fmt.Errorf("core: tool %s: %w", call.Name, err)
	}
	out, err := t.Run(ctx, args)
	if err != nil {
		return "", fmt.Errorf("core: tool %s: %w", call.Name, err)
	}
	return out, nil
}

// objectArgs validates that args are a JSON object and returns them normalized.
func objectArgs(args json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(args)
	if len(trimmed) == 0 {
		return json.RawMessage("{}"), nil
	}
	var probe any
	if err := json.Unmarshal(trimmed, &probe); err != nil {
		return nil, fmt.Errorf("arguments are not valid JSON: %w", err)
	}
	if _, object := probe.(map[string]any); !object {
		return nil, errors.New("arguments must be a JSON object")
	}
	return trimmed, nil
}

// ToolCall is one assistant request to run a tool. Arguments hold the raw JSON
// object the model produced.
type ToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"-"`
}

// MarshalJSON writes the nested form OpenAI-compatible APIs expect, with the
// arguments as a JSON string.
func (c ToolCall) MarshalJSON() ([]byte, error) {
	args := bytes.TrimSpace(c.Arguments)
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	return json.Marshal(struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	}{
		ID:   c.ID,
		Type: "function",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: c.Name, Arguments: string(args)},
	})
}

// UnmarshalJSON reads a tool call from either the nested OpenAI form or a flat
// form, and accepts arguments either as an object or as a JSON string.
func (c *ToolCall) UnmarshalJSON(data []byte) error {
	var wire struct {
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Function  *struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		} `json:"function"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return fmt.Errorf("core: decode tool call: %w", err)
	}
	c.ID = wire.ID
	args := wire.Arguments
	c.Name = wire.Name
	if wire.Function != nil {
		c.Name = wire.Function.Name
		if len(wire.Function.Arguments) > 0 {
			args = wire.Function.Arguments
		}
	}
	normalized, err := rawArgs(c.Name, args)
	if err != nil {
		return err
	}
	c.Arguments = normalized
	return nil
}

// rawArgs normalizes tool arguments coming from a server.
func rawArgs(name string, args json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(args)
	if len(trimmed) == 0 {
		return json.RawMessage("{}"), nil
	}
	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return nil, fmt.Errorf("core: tool %s: arguments are not valid JSON: %w", name, err)
		}
		trimmed = bytes.TrimSpace([]byte(text))
		if len(trimmed) == 0 {
			return json.RawMessage("{}"), nil
		}
	}
	if !json.Valid(trimmed) {
		return nil, fmt.Errorf("core: tool %s: arguments are not valid JSON", name)
	}
	return append(json.RawMessage(nil), trimmed...), nil
}
