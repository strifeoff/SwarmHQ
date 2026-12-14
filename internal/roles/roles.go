// Package roles holds the role list of the interface chat: the cards the user
// adds, edits, and removes on the top of the page. One role is the main one —
// it receives the questions of the user and delegates the work to the others
// through the task tools; the rest receive their tasks from it alone. The list
// lives in a small versioned JSON file next to the settings; a new chat starts
// with no roles, and the user adds them from the interface. Every saved role is
// collected into the role library (rollib), so a role taken out of the chat can
// be added back from the catalog instead of being recreated.
package roles

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"agentum/internal/core"
)

// Version is the format version this package writes and accepts.
const Version = 1

// FileName is the name of the role file, next to the settings.
const FileName = "roles.json"

// Role is one card of the interface: a named participant with its model, its
// optional system prompt, and the tools it may use. Main marks the role the
// user talks to; exactly one role of a document is main.
type Role struct {
	Limits *core.RoleLimits `json:"limits,omitempty"`
	Name   string           `json:"name"`
	Model  string           `json:"model,omitempty"`
	System string           `json:"system,omitempty"`
	Tools  []string         `json:"tools,omitempty"`
	Main   bool             `json:"main,omitempty"`
	// Reasoning is the reasoning effort the role asks of its model: "",
	// "minimal", "low", "medium", or "high". Absent means the model decides.
	Reasoning string `json:"reasoning,omitempty"`
}

// Doc is the whole role file.
type Doc struct {
	Version int    `json:"version"`
	Roles   []Role `json:"roles"`
}

// Load reads the role file. A missing file is an empty document — a new chat
// starts with no roles at all, and the user adds them from the interface; a
// broken or foreign-version file is an error, never a silent reset.
func Load(path string) (Doc, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Doc{Version: Version}, nil
	}
	if err != nil {
		return Doc{}, err
	}
	return Parse(data)
}

// Parse decodes and validates the role document.
func Parse(data []byte) (Doc, error) {
	var doc Doc
	if err := json.Unmarshal(data, &doc); err != nil {
		return Doc{}, fmt.Errorf("roles: разбор файла: %w", err)
	}
	if doc.Version != Version {
		return Doc{}, fmt.Errorf("roles: неподдержанная версия файла %d (ожидалась %d)", doc.Version, Version)
	}
	if err := doc.Validate(); err != nil {
		return Doc{}, err
	}
	return doc, nil
}

// Validate checks the document: an empty list is a valid new chat, otherwise
// the names must be unique and non-empty, and at most one role is main — the
// interface talks to the main one, or to the first role when none is marked.
func (d Doc) Validate() error {
	if len(d.Roles) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(d.Roles))
	mains := 0
	for i, role := range d.Roles {
		name := strings.TrimSpace(role.Name)
		switch {
		case name == "":
			return fmt.Errorf("roles: роль #%d: укажите название", i+1)
		case seen[name]:
			return fmt.Errorf("roles: повторяющееся название роли %q", name)
		}
		seen[name] = true
		if role.Main {
			mains++
		}
		if role.Limits != nil {
			if err := role.Limits.Validate(); err != nil {
				return fmt.Errorf("роль %q: %w", name, err)
			}
		}
		if role.Reasoning != "" && !core.ValidReasoning(role.Reasoning) {
			return fmt.Errorf("roles: роль %q: неизвестное усилие рассуждения %q", name, role.Reasoning)
		}
	}
	if mains > 1 {
		return fmt.Errorf("roles: главная роль нужна ровно одна (сейчас %d); отметьте её карточку", mains)
	}
	return nil
}

// Marshal encodes the document for the file.
func (d Doc) Marshal() ([]byte, error) {
	out := Doc{Version: Version, Roles: d.Roles}
	if out.Roles == nil {
		out.Roles = []Role{}
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// Save writes the document atomically: a temporary file in the same directory
// is renamed over the target, so a failed write never leaves a half file.
func Save(path string, doc Doc) error {
	data, err := doc.Marshal()
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
