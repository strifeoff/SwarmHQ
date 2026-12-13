package builtin

import (
	"path"
	"strings"

	"agentum/internal/workspace"
)

// ignorePattern is one .gitignore-like rule: a glob matched against entry
// names, or against the full slash path when the pattern contains a slash.
// A trailing slash in the source pattern restricts the rule to directories.
type ignorePattern struct {
	pattern string
	dirOnly bool
}

// loadIgnore reads .gitignore-like rules from a workspace file. A missing or
// unreadable file simply contributes no rules.
func loadIgnore(ws workspace.Workspace, file string) []ignorePattern {
	data, err := ws.ReadFile(file)
	if err != nil {
		return nil
	}
	var patterns []ignorePattern
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue // Comments and negations are not supported.
		}
		p := ignorePattern{pattern: line}
		if strings.HasPrefix(p.pattern, "/") {
			p.pattern = strings.TrimPrefix(p.pattern, "/")
		}
		if strings.HasSuffix(p.pattern, "/") {
			p.dirOnly = true
			p.pattern = strings.TrimSuffix(p.pattern, "/")
		}
		if p.pattern == "" {
			continue
		}
		patterns = append(patterns, p)
	}
	return patterns
}

// matchIgnore reports whether an entry is excluded by the given rules. rel is
// the slash path of the entry's directory inside the workspace.
func matchIgnore(entry workspace.Entry, rel string, patterns []ignorePattern) bool {
	for _, p := range patterns {
		if p.dirOnly && !entry.Dir {
			continue
		}
		if !strings.Contains(p.pattern, "/") {
			if ok, err := path.Match(p.pattern, entry.Name); err == nil && ok {
				return true
			}
			continue
		}
		full := path.Join(rel, entry.Name)
		if ok, err := path.Match(p.pattern, full); err == nil && ok {
			return true
		}
	}
	return false
}
