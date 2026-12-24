package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"agentum/internal/core"
	"agentum/internal/workspace"
)

// DefaultListMaxEntries is the default limit of list_dir output.
const DefaultListMaxEntries = 200

// maxListDepth bounds how deep list_dir recurses.
const maxListDepth = 20

// listDir lists the contents of a workspace directory, optionally recursive.
type listDir struct {
	ws         workspace.Workspace
	maxEntries int
}

// NewListDir creates the list_dir tool. A non-positive maxEntries falls back
// to DefaultListMaxEntries.
func NewListDir(ws workspace.Workspace, maxEntries int) core.Tool {
	if maxEntries <= 0 {
		maxEntries = DefaultListMaxEntries
	}
	return &listDir{ws: ws, maxEntries: maxEntries}
}

func (*listDir) Name() string { return "list_dir" }

func (*listDir) Description() string {
	return "Показать содержимое каталога рабочей области. Аргументы: path — каталог (по умолчанию корень); recursive — обходить вложенные каталоги (по умолчанию false)."
}

func (*listDir) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path":      map[string]any{"type": "string", "description": "путь каталога внутри рабочей области (по умолчанию корень)"},
			"recursive": map[string]any{"type": "boolean", "description": "обходить вложенные каталоги (по умолчанию false)"},
		},
	}
}

func (t *listDir) Run(ctx context.Context, args json.RawMessage) (string, error) {
	if ctxDone(ctx) {
		return "", ctx.Err()
	}
	var input struct {
		Path      string `json:"path"`
		Recursive bool   `json:"recursive"`
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	if input.Path == "" {
		input.Path = "."
	}
	if _, err := t.ws.Stat(input.Path); err != nil {
		return "", fmt.Errorf("не удалось открыть %s: %w", input.Path, err)
	}
	state := &listState{limit: t.maxEntries}
	t.walk(input.Path, 0, input.Recursive, state)
	if state.truncated {
		state.lines = append(state.lines, fmt.Sprintf("… достигнут лимит %d записей, список неполный", state.limit))
	}
	if len(state.lines) == 0 {
		return "каталог пуст", nil
	}
	return strings.Join(state.lines, "\n") + "\n", nil
}

// listState collects list_dir output and enforces the entry limit.
type listState struct {
	lines     []string
	limit     int
	truncated bool
	stopped   bool
}

// walk appends the entries of dir to the state, recursing into subdirectories
// when recursive is set and the depth limit allows.
func (t *listDir) walk(dir string, depth int, recursive bool, state *listState) {
	if state.stopped {
		return
	}
	entries, err := t.ws.ListDir(dir)
	if err != nil {
		state.lines = append(state.lines, fmt.Sprintf("ошибка: %s: %v", dir, err))
		state.stopped = true
		return
	}
	for _, entry := range entries {
		if len(state.lines) >= state.limit {
			state.truncated = true
			state.stopped = true
			return
		}
		if entry.Dir {
			state.lines = append(state.lines, entry.Path+"/")
			if recursive && depth < maxListDepth {
				t.walk(entry.Path, depth+1, recursive, state)
			}
			continue
		}
		state.lines = append(state.lines, fmt.Sprintf("%s (%d байт)", entry.Path, entry.Size))
	}
}
