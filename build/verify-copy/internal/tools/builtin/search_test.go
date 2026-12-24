package builtin

import (
	"strings"
	"testing"

	"agentum/internal/workspace"
)

// newSearchWS builds a workspace with files for the search tests, including
// ignored paths, a binary file, and a .git directory.
func newSearchWS(t *testing.T) *workspace.LocalFS {
	t.Helper()
	ws := newWS(t)
	files := map[string]string{
		"main.go":       "package main\n\nfunc main() {}\n",
		"readme.md":     "# Проект\nИщи needle здесь.\n",
		"internal/x.go": "package internal\nvar Needle = 1\n",
		"build/out.log": "stale needle line\n",
		"notes.txt":     "IGNORED needle\n",
		".git/config":   "needle in git dir\n",
		".gitignore":    "notes.txt\nbuild/\n*.log\n",
		"bin/tool.exe":  "\x00\x01binary needle\x00",
	}
	for name, body := range files {
		if err := ws.WriteFile(name, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	return ws
}

func TestSearchSubstring(t *testing.T) {
	ws := newSearchWS(t)
	tool := NewSearch(ws, 0)

	out, err := call(t, tool, `{"pattern":"needle"}`)
	if err != nil {
		t.Fatal(err)
	}
	// Case-insensitive by default; ignored paths and .git are skipped.
	for _, want := range []string{"readme.md:2", "internal/x.go:2"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{"notes.txt", "build/", ".git/", "binary", "main.go"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("output contains %q:\n%s", unwanted, out)
		}
	}
}

func TestSearchCaseSensitive(t *testing.T) {
	ws := newSearchWS(t)
	tool := NewSearch(ws, 0)
	out, err := call(t, tool, `{"pattern":"Needle","case_sensitive":true}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "internal/x.go:2") {
		t.Errorf("missing the exact-case match:\n%s", out)
	}
	if strings.Contains(out, "readme.md") {
		t.Errorf("case-sensitive search matched a different word:\n%s", out)
	}
}

func TestSearchRegex(t *testing.T) {
	ws := newSearchWS(t)
	tool := NewSearch(ws, 0)
	out, err := call(t, tool, `{"pattern":"^func \\w+","regex":true}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "main.go:3") {
		t.Errorf("missing the regex match:\n%s", out)
	}
	if _, err := call(t, tool, `{"pattern":"([","regex":true}`); err == nil {
		t.Error("accepted an invalid regex")
	}
}

func TestSearchNoMatchesAndErrors(t *testing.T) {
	ws := newSearchWS(t)
	tool := NewSearch(ws, 0)
	out, err := call(t, tool, `{"pattern":"absent-xyz"}`)
	if err != nil || out != "совпадений не найдено" {
		t.Errorf("no-match output = %q, %v", out, err)
	}
	if _, err := call(t, tool, `{}`); err == nil {
		t.Error("accepted an empty pattern")
	}
	if _, err := call(t, tool, `{"pattern":"x","path":"nope"}`); err == nil {
		t.Error("searched a missing directory")
	}
}

func TestSearchLimit(t *testing.T) {
	ws := newWS(t)
	for i := 0; i < 9; i++ {
		name := "f" + string(rune('a'+i)) + ".txt"
		if err := ws.WriteFile(name, []byte("match line\n")); err != nil {
			t.Fatal(err)
		}
	}
	tool := NewSearch(ws, 3)
	out, err := call(t, tool, `{"pattern":"match"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "лимит") {
		t.Errorf("output lacks the limit marker:\n%s", out)
	}
	if lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n"); len(lines) != 4 {
		t.Errorf("output has %d lines, want 3 matches plus the marker:\n%s", len(lines), out)
	}
}
