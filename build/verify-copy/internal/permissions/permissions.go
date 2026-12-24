// Package permissions holds the command patterns the user allowed once and
// for all: a command matching a pattern runs without a confirmation dialog,
// everything else still asks. The list lives in a versioned JSON file inside
// the state directory, shared by both contours like the keystore, so an
// allowance given in the dev contour carries to the stable one.
//
// A pattern matches a command when the command equals the pattern, or starts
// with it at a word boundary. Auto-approval is conservative on purpose: a
// command carrying shell chaining or substitution characters (;, &&, ||, |,
// >, <, backtick, $() is approved only by an exact match with a stored
// pattern, never by a prefix, so an allowed pattern cannot be stretched into
// a different command. A chain such as "go build ./... && go test ./..."
// therefore needs its own exact entry in the list.
package permissions

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Version is the format version this package writes and accepts.
const Version = 1

// FileName is the permissions file inside the state directory.
const FileName = "permissions.json"

// List is the allowed-pattern storage of one run, backed by the permissions
// file and safe for concurrent use.
type List struct {
	path     string
	mu       sync.Mutex
	patterns []string
}

// Load reads the permissions file of the state directory dir. A missing file
// is an empty list; a broken or newer-than-supported file is an error, so the
// caller can report it instead of silently losing the allowances.
func Load(dir string) (*List, error) {
	l := &List{path: filepath.Join(dir, FileName)}
	data, err := os.ReadFile(l.path)
	if errors.Is(err, os.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, fmt.Errorf("permissions: read %s: %w", l.path, err)
	}
	var doc struct {
		Version  int      `json:"version"`
		Patterns []string `json:"patterns"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("permissions: decode %s: %w", l.path, err)
	}
	if doc.Version > Version {
		return nil, fmt.Errorf("permissions: %s: версия %d выше поддерживаемой %d", l.path, doc.Version, Version)
	}
	for _, p := range doc.Patterns {
		if p = strings.TrimSpace(p); p != "" {
			l.patterns = append(l.patterns, p)
		}
	}
	return l, nil
}

// New returns an in-memory list, for the tests and the runs without a state
// directory.
func New() *List { return &List{} }

// Path returns the file the list is stored in, empty for an in-memory list.
func (l *List) Path() string { return l.path }

// Patterns returns the allowed patterns in order; an empty list returns an
// empty slice, never nil, so the JSON stays an array.
func (l *List) Patterns() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]string, 0, len(l.patterns))
	return append(out, l.patterns...)
}

// Match reports whether the command is allowed without a confirmation.
func (l *List) Match(command string) bool {
	command = strings.TrimSpace(command)
	if command == "" {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	chained := hasChain(command)
	for _, pattern := range l.patterns {
		if command == pattern {
			return true
		}
		// A chained command passes only the exact match above: its prefix
		// says nothing about the rest of the chain.
		if chained {
			continue
		}
		if strings.HasPrefix(command, pattern) {
			rest := command[len(pattern):]
			if rest == "" || rest[0] == ' ' || rest[0] == '\t' {
				return true
			}
		}
	}
	return false
}

// Add appends a pattern and persists the change; an empty or duplicate
// pattern is refused.
func (l *List) Add(pattern string) error {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return errors.New("permissions: пустая маска команды")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, p := range l.patterns {
		if p == pattern {
			return nil // already allowed
		}
	}
	l.patterns = append(l.patterns, pattern)
	return l.save()
}

// Remove deletes a pattern and persists the change; an unknown pattern is
// an error.
func (l *List) Remove(pattern string) error {
	pattern = strings.TrimSpace(pattern)
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, p := range l.patterns {
		if p == pattern {
			l.patterns = append(l.patterns[:i], l.patterns[i+1:]...)
			return l.save()
		}
	}
	return fmt.Errorf("permissions: маска не найдена: %s", pattern)
}

// hasChain reports whether the command carries shell chaining or
// substitution characters, which never pass the auto-approval.
func hasChain(command string) bool {
	return strings.ContainsAny(command, ";|&><`") || strings.Contains(command, "$(")
}

// save writes the whole list to the file, creating the directory when needed.
func (l *List) save() error {
	if l.path == "" {
		return nil // an in-memory list persists nowhere
	}
	doc := struct {
		Version  int      `json:"version"`
		Patterns []string `json:"patterns"`
	}{Version: Version, Patterns: l.patterns}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return fmt.Errorf("permissions: mkdir: %w", err)
	}
	if err := os.WriteFile(l.path, data, 0o600); err != nil {
		return fmt.Errorf("permissions: write %s: %w", l.path, err)
	}
	return nil
}

// Wrap returns an approval callback that skips the dialog for commands the
// list allows; a nil list disables the shortcut, and a nil ask refuses
// everything the list does not cover, exactly like the run_command tool.
func Wrap(ask func(string) (bool, error), list *List) func(string) (bool, error) {
	return func(command string) (bool, error) {
		if list != nil && list.Match(command) {
			return true, nil
		}
		if ask == nil {
			return false, nil
		}
		return ask(command)
	}
}
