package builtin

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strings"

	"agentum/internal/workspace"
)

// newMatcher compiles the search pattern.
func newMatcher(pattern string, regex, caseSensitive bool) (matcher, error) {
	if regex {
		if !caseSensitive {
			pattern = "(?i)" + pattern
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return matcher{}, fmt.Errorf("некорректное регулярное выражение: %w", err)
		}
		return matcher{re: re}, nil
	}
	if !caseSensitive {
		pattern = strings.ToLower(pattern)
	}
	return matcher{substr: pattern, fold: !caseSensitive}, nil
}

// matcher reports whether a line contains the search pattern.
type matcher struct {
	re     *regexp.Regexp // set in regex mode
	substr string         // folded substring in substring mode
	fold   bool
}

func (m matcher) find(line string) bool {
	if m.re != nil {
		return m.re.MatchString(line)
	}
	if m.fold {
		return strings.Contains(strings.ToLower(line), m.substr)
	}
	return strings.Contains(line, m.substr)
}

// searchState collects matches and enforces the limits. contextLines is how
// many lines around a match are reported with it.
type searchState struct {
	lines        []string
	limit        int
	scanned      int
	truncated    bool
	stopped      bool
	contextLines int
	matches      int
}

// walk searches dir and its subdirectories. ignores are the .gitignore-like
// patterns that apply to this directory; rel is the slash path of dir inside
// the workspace.
func (t *searchTool) walk(ctx context.Context, dir, rel string, ignores []ignorePattern, m matcher, state *searchState) error {
	if state.stopped || ctx.Err() != nil {
		return nil
	}
	entries, err := t.ws.ListDir(dir)
	if err != nil {
		return fmt.Errorf("не удалось открыть каталог %s: %w", dir, err)
	}
	// Patterns of this directory's .gitignore extend the inherited ones.
	ignores = append(ignores, loadIgnore(t.ws, path.Join(rel, ".gitignore"))...)
	for _, entry := range entries {
		if state.stopped || ctx.Err() != nil {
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
			if err := t.walk(ctx, entry.Path, child, ignores, m, state); err != nil {
				return err
			}
			continue
		}
		if err := t.searchFile(entry, m, state); err != nil {
			return err
		}
	}
	return nil
}

// searchFile scans one file for matches. Unreadable, oversized, and binary
// files are skipped silently. With context lines, the windows around the
// matches are merged, and the gap between distant groups is marked.
func (t *searchTool) searchFile(entry workspace.Entry, m matcher, state *searchState) error {
	if state.scanned >= t.maxFiles || entry.Size > t.maxFileBytes {
		return nil
	}
	data, err := t.ws.ReadFile(entry.Path)
	if err != nil {
		return nil
	}
	state.scanned++
	if isBinary(data) {
		return nil
	}
	lines := strings.Split(string(data), "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1] // A trailing newline is not an empty line.
	}
	ctx := state.contextLines
	last := -1 // The last line index already reported.
	groupOpen := false
	for i, line := range lines {
		if !m.find(line) {
			continue
		}
		if state.matches >= state.limit {
			state.truncated = true
			state.stopped = true
			return nil
		}
		state.matches++
		start := i - ctx
		if start < 0 {
			start = 0
		}
		end := i + ctx
		if end > len(lines)-1 {
			end = len(lines) - 1
		}
		if groupOpen && start > last+1 {
			state.lines = append(state.lines, "--")
			groupOpen = false
		}
		for j := start; j <= end; j++ {
			if j <= last {
				continue // already reported by a previous window
			}
			text := strings.TrimRight(lines[j], "\r")
			if runes := []rune(text); len(runes) > maxSearchLineRunes {
				text = string(runes[:maxSearchLineRunes]) + "…"
			}
			mark := ":"
			if j != i {
				mark = "-"
			}
			state.lines = append(state.lines, fmt.Sprintf("%s:%d%s %s", entry.Path, j+1, mark, text))
		}
		last = end
		groupOpen = true
	}
	return nil
}

// isBinary reports whether the start of the data looks like binary content.
func isBinary(data []byte) bool {
	head := data
	if len(head) > 512 {
		head = head[:512]
	}
	for _, b := range head {
		if b == 0 {
			return true
		}
	}
	return false
}
