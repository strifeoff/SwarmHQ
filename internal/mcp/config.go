// Package mcp connects Agentum to Model Context Protocol servers. A server is
// a local program that Agentum starts as a subprocess and speaks to over stdio;
// the client supervises that process, starting it when it is first needed,
// restarting it when it dies, and closing it when the run ends. Every tool a
// server offers is wrapped as a core.Tool, so the rest of the code never
// notices that the tool lives in another process.
package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// ServerConfig is one entry of the "mcpServers" section of the settings file:
// the program Agentum starts and the environment it starts it with.
type ServerConfig struct {
	// Name identifies the server in the settings and in the names of its tools.
	Name string `json:"-"`
	// Command is the program to start; it must be on the PATH or absolute.
	Command string `json:"command"`
	// Args are the arguments the program is started with.
	Args []string `json:"args"`
	// Env adds or overrides environment variables of the subprocess. They are
	// added on top of the environment Agentum itself runs with.
	Env map[string]string `json:"env"`
}

// section is the wire shape of the settings: only the part Agentum cares about.
type section struct {
	Servers map[string]ServerConfig `json:"mcpServers"`
}

// ParseServers reads the "mcpServers" section of a settings file. The servers
// come back in name order so that tool registration is reproducible; a missing
// section simply means no servers, which is the default.
func ParseServers(data []byte) ([]ServerConfig, error) {
	var raw section
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("mcp: разбор настроек: %w", err)
	}
	names := make([]string, 0, len(raw.Servers))
	for name := range raw.Servers {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]ServerConfig, 0, len(names))
	for _, name := range names {
		cfg := raw.Servers[name]
		cfg.Name = name
		if err := cfg.validate(); err != nil {
			return nil, fmt.Errorf("mcp: сервер %q: %w", name, err)
		}
		out = append(out, cfg)
	}
	return out, nil
}

// validate checks one server configuration.
func (c ServerConfig) validate() error {
	switch {
	case strings.TrimSpace(c.Command) == "":
		return errors.New("нужен command")
	case strings.ContainsAny(c.Command, "\t\r\n") || strings.Contains(c.Command, " ") && !filepath.IsAbs(c.Command):
		return fmt.Errorf("command %q не является одной командой", c.Command)
	}
	for name := range c.Env {
		if strings.TrimSpace(name) == "" || strings.ContainsAny(name, " \t\r\n=") {
			return fmt.Errorf("недопустимое имя переменной окружения %q", name)
		}
	}
	return nil
}

// Environment renders the configured variables the way exec.Cmd wants them, in
// a stable order so that a restart does not change the environment.
func (c ServerConfig) Environment() []string {
	if len(c.Env) == 0 {
		return nil
	}
	names := make([]string, 0, len(c.Env))
	for name := range c.Env {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]string, 0, len(names))
	for _, name := range names {
		out = append(out, name+"="+c.Env[name])
	}
	return out
}
