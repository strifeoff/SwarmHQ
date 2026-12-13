package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"agentum/internal/core"
	"agentum/internal/workspace"
)

// Limits of the search tool: how many matches, how large a file, and how
// many files are examined before the search stops.
const (
	DefaultSearchMaxResults  = 100
	DefaultSearchMaxFileByte = 1 << 20
	DefaultSearchMaxFiles    = 2000
)

// maxSearchLineRunes truncates one matched line in the output.
const maxSearchLineRunes = 160

// maxSearchContext bounds the context lines around a match.
const maxSearchContext = 10

// searchTool finds lines matching a substring or a regular expression in the
// workspace files, skipping .git and .gitignore-like patterns.
type searchTool struct {
	ws           workspace.Workspace
	maxResults   int
	maxFileBytes int64
	maxFiles     int
}

// NewSearch creates the search tool. A non-positive maxResults falls back to
// DefaultSearchMaxResults.
func NewSearch(ws workspace.Workspace, maxResults int) core.Tool {
	if maxResults <= 0 {
		maxResults = DefaultSearchMaxResults
	}
	return &searchTool{ws: ws, maxResults: maxResults, maxFileBytes: DefaultSearchMaxFileByte, maxFiles: DefaultSearchMaxFiles}
}

func (*searchTool) Name() string { return "search" }

func (*searchTool) Description() string {
	return "Найти строки по подстроке или регулярному выражению во всех текстовых файлах рабочей области. Каталоги .git и пути из .gitignore пропускаются. Аргументы: pattern — что искать; path — каталог поиска (по умолчанию корень); regex — интерпретировать как регулярное выражение; case_sensitive — учитывать регистр (по умолчанию нет); context_lines — строк контекста до и после совпадения (по умолчанию 0). Строки совпадений помечены «путь:строка:», контекста — «путь-строка-»."
}

func (*searchTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"pattern":        map[string]any{"type": "string", "description": "искомая подстрока или регулярное выражение"},
			"path":           map[string]any{"type": "string", "description": "каталог начала поиска (по умолчанию корень)"},
			"regex":          map[string]any{"type": "boolean", "description": "искать как регулярное выражение (по умолчанию false)"},
			"case_sensitive": map[string]any{"type": "boolean", "description": "учитывать регистр (по умолчанию нет)"},
			"context_lines":  map[string]any{"type": "integer", "description": "сколько строк контекста до и после каждого совпадения (по умолчанию 0, максимум 10)"},
		},
		"required": []string{"pattern"},
	}
}

func (t *searchTool) Run(ctx context.Context, args json.RawMessage) (string, error) {
	if ctxDone(ctx) {
		return "", ctx.Err()
	}
	var input struct {
		Pattern       string `json:"pattern"`
		Path          string `json:"path"`
		Regex         bool   `json:"regex"`
		CaseSensitive bool   `json:"case_sensitive"`
		ContextLines  int    `json:"context_lines"`
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	if input.Pattern == "" {
		return "", fmt.Errorf("не передан аргумент pattern")
	}
	if input.ContextLines < 0 {
		input.ContextLines = 0
	}
	if input.ContextLines > maxSearchContext {
		input.ContextLines = maxSearchContext
	}
	if input.Path == "" {
		input.Path = "."
	}
	matcher, err := newMatcher(input.Pattern, input.Regex, input.CaseSensitive)
	if err != nil {
		return "", err
	}
	state := &searchState{limit: t.maxResults, contextLines: input.ContextLines}
	if err := t.walk(ctx, input.Path, ".", nil, matcher, state); err != nil {
		return "", err
	}
	if state.truncated {
		state.lines = append(state.lines, fmt.Sprintf("… достигнут лимит %d совпадений, список неполный", state.limit))
	}
	if state.scanned >= t.maxFiles {
		state.lines = append(state.lines, fmt.Sprintf("… просмотрено не более %d файлов, поиск может быть неполным", t.maxFiles))
	}
	if len(state.lines) == 0 {
		return "совпадений не найдено", nil
	}
	return strings.Join(state.lines, "\n") + "\n", nil
}
