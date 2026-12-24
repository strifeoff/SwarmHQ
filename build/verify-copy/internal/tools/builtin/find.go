package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"agentum/internal/core"
	"agentum/internal/workspace"
)

// DefaultFindMaxResults is the default number of paths find_file reports.
const DefaultFindMaxResults = 200

// findFile lists workspace files whose names match a glob pattern, walking
// the tree the same way search does and skipping .git and .gitignore-like
// paths. It answers the question search cannot: where are the files.
type findFile struct {
	ws         workspace.Workspace
	maxResults int
}

// NewFindFile creates the find_file tool. A non-positive maxResults falls
// back to DefaultFindMaxResults.
func NewFindFile(ws workspace.Workspace, maxResults int) core.Tool {
	if maxResults <= 0 {
		maxResults = DefaultFindMaxResults
	}
	return &findFile{ws: ws, maxResults: maxResults}
}

func (*findFile) Name() string { return "find_file" }

func (*findFile) Description() string {
	return "Найти файлы по маске имени, обходя подкаталоги; каталоги .git и пути из .gitignore пропускаются. Маска совпадает с именем файла (*.go, *_test.go); маска со слэшем — с путём целиком (cmd/*.go). Аргументы: pattern — маска имени; path — каталог начала поиска (по умолчанию корень)."
}

func (*findFile) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"pattern": map[string]any{"type": "string", "description": "маска имени файла, например *.go"},
			"path":    map[string]any{"type": "string", "description": "каталог начала поиска (по умолчанию корень)"},
		},
		"required": []string{"pattern"},
	}
}

func (t *findFile) Run(ctx context.Context, args json.RawMessage) (string, error) {
	if ctxDone(ctx) {
		return "", ctx.Err()
	}
	var input struct {
		Pattern string `json:"pattern"`
		Path    string `json:"path"`
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	pattern := strings.TrimSpace(input.Pattern)
	if pattern == "" {
		return "", fmt.Errorf("не передан аргумент pattern")
	}
	if _, err := path.Match(pattern, "x"); err != nil {
		return "", fmt.Errorf("некорректная маска %q: %w", pattern, err)
	}
	if input.Path == "" {
		input.Path = "."
	}
	state := &findState{limit: t.maxResults, pattern: pattern}
	if err := t.walk(ctx, input.Path, ".", nil, state); err != nil {
		return "", err
	}
	if state.truncated {
		state.found = append(state.found, fmt.Sprintf("… достигнут лимит %d файлов, список неполный", state.limit))
	}
	if len(state.found) == 0 {
		return "файлов не найдено", nil
	}
	return strings.Join(state.found, "\n") + "\n", nil
}

// findState collects the matches and enforces the limits.
type findState struct {
	pattern   string
	found     []string
	limit     int
	truncated bool
}

// walk searches dir and its subdirectories for files matching the pattern.
func (t *findFile) walk(ctx context.Context, dir, rel string, ignores []ignorePattern, state *findState) error {
	if ctx.Err() != nil || len(state.found) >= state.limit {
		return nil
	}
	entries, err := t.ws.ListDir(dir)
	if err != nil {
		return fmt.Errorf("не удалось открыть каталог %s: %w", dir, err)
	}
	ignores = append(ignores, loadIgnore(t.ws, path.Join(rel, ".gitignore"))...)
	for _, entry := range entries {
		if ctx.Err() != nil || len(state.found) >= state.limit {
			return nil
		}
		if entry.Name == ".git" && entry.Dir {
			continue
		}
		if matchIgnore(entry, rel, ignores) {
			continue
		}
		child := path.Join(rel, entry.Name)
		if entry.Dir {
			if err := t.walk(ctx, entry.Path, child, ignores, state); err != nil {
				return err
			}
			continue
		}
		if t.matches(state.pattern, entry.Name, child) {
			if len(state.found) >= state.limit {
				state.truncated = true
				return nil
			}
			state.found = append(state.found, filepath.ToSlash(child))
		}
	}
	return nil
}

// matches reports whether the pattern picks the file: a pattern with a slash
// is matched against the whole relative path, any other against the name.
func (t *findFile) matches(pattern, name, rel string) bool {
	if strings.Contains(pattern, "/") {
		ok, err := path.Match(pattern, rel)
		return err == nil && ok
	}
	ok, err := path.Match(pattern, name)
	return err == nil && ok
}
