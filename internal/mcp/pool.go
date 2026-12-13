package mcp

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"

	"agentum/internal/core"
)

// Pool holds the configured servers and the tools they offer. It is the one
// object the rest of Agentum talks to: it registers tools into a registry,
// reports what the servers are doing, and stops every process on Close.
//
// A pool never connects on its own. Servers are started by the first request that
// needs them, so a project that does not use a server never pays for its process.
type Pool struct {
	clients []*Client
	// tools maps a server tool name to the adapter that calls it.
	tools map[string]*tool
	// order keeps the tool names in a stable order for listing.
	order []string
}

// NewPool builds the clients of the configured servers. No process is started
// here; call Tools or Status for that.
func NewPool(configs []ServerConfig, opts Options) *Pool {
	pool := &Pool{tools: make(map[string]*tool)}
	for _, cfg := range configs {
		client := NewClient(cfg, opts)
		pool.clients = append(pool.clients, client)
	}
	return pool
}

// Servers returns the clients of the pool, in configuration order.
func (p *Pool) Servers() []*Client {
	if p == nil {
		return nil
	}
	return append([]*Client(nil), p.clients...)
}

// Len returns how many servers are configured.
func (p *Pool) Len() int {
	if p == nil {
		return 0
	}
	return len(p.clients)
}

// Empty reports whether no servers are configured, which is the default.
func (p *Pool) Empty() bool { return p.Len() == 0 }

// Tools starts every configured server, collects the tools it offers, and
// registers them in the registry given. A server that cannot be started does not
// fail the whole pool: its failure is remembered and reported by Status, while
// the other servers still contribute their tools. This keeps one broken program
// from stopping a project that uses several.
func (p *Pool) Tools(ctx context.Context, registry *core.ToolRegistry) error {
	if p == nil {
		return nil
	}
	var problems []string
	for _, client := range p.clients {
		tools, err := client.ListTools(ctx)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", client.Name(), err))
			continue
		}
		if err := p.register(client, tools, registry); err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", client.Name(), err))
		}
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// register adds the adapters of one server to the pool and to the registry.
func (p *Pool) register(client *Client, tools []mcp.Tool, registry *core.ToolRegistry) error {
	for _, listed := range tools {
		adapter := &tool{
			server: client.Name(),
			tool:   listed,
			call:   client.CallTool,
		}
		name := adapter.Name()
		if namePattern.MatchString(name) == false {
			return fmt.Errorf("имя инструмента %q не подходит для API модели", name)
		}
		if existing, ok := p.tools[name]; ok {
			// Two servers offering the same cleaned-up name would silently
			// shadow each other, so the clash is reported instead.
			return fmt.Errorf("имя инструмента %q повторяется (сервер %s и %s)",
				name, existing.server, client.Name())
		}
		p.tools[name] = adapter
		p.order = append(p.order, name)
		if registry != nil {
			if err := registry.Register(adapter); err != nil {
				return err
			}
		}
	}
	return nil
}

// Tool returns the adapter registered under name.
func (p *Pool) Tool(name string) (*tool, bool) {
	if p == nil {
		return nil, false
	}
	t, ok := p.tools[name]
	return t, ok
}

// ToolNames returns the names of the tools of every server that could be read,
// in a stable order.
func (p *Pool) ToolNames() []string {
	if p == nil {
		return nil
	}
	out := append([]string(nil), p.order...)
	sort.Strings(out)
	return out
}

// ServerStatus is what the /mcp command prints about one server: where it is
// from, how it is doing, and which tools it offers.
type ServerStatus struct {
	// Name is the configured name of the server.
	Name string
	// Command is the program the server is started with.
	Command string
	// State is the current state of the subprocess.
	State State
	// Error explains why the server is not running, when it is not.
	Error error
	// Restarts is how many times the subprocess has been started again.
	Restarts int
	// Tools are the names the model sees, in the order the server lists them.
	Tools []string
	// Started reports whether the subprocess is alive right now.
	Started bool
}

// Status reports every configured server. It does not start anything: the state
// shown is the state the servers are in after the calls that were already made.
func (p *Pool) Status() []ServerStatus {
	if p == nil {
		return nil
	}
	out := make([]ServerStatus, 0, len(p.clients))
	for _, client := range p.clients {
		status := ServerStatus{
			Name:     client.Name(),
			Command:  client.Command(),
			State:    client.State(),
			Error:    client.LastError(),
			Restarts: client.Restarts(),
			Started:  client.State() == StateRunning,
		}
		for _, listed := range client.CachedTools() {
			status.Tools = append(status.Tools, ToolName(client.Name(), listed.Name))
		}
		out = append(out, status)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Close stops every server process. It returns the first failure, if any.
func (p *Pool) Close() error {
	if p == nil {
		return nil
	}
	var first error
	for _, client := range p.clients {
		if err := client.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}
