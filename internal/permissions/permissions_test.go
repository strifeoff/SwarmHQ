package permissions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMatch checks the matching rules: exact equality, a word-boundary
// prefix, and the rule for chained commands: an exact match only.
func TestMatch(t *testing.T) {
	l := New()
	if err := l.Add("sh scripts/check.sh"); err != nil {
		t.Fatal(err)
	}
	if err := l.Add("git status"); err != nil {
		t.Fatal(err)
	}
	if err := l.Add("go build ./... && go test ./..."); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		command string
		want    bool
	}{
		{"sh scripts/check.sh", true},
		{"sh scripts/check.sh ", true},      // trailing space is trimmed
		{"sh scripts/check.sh ./...", true}, // a prefix at a word boundary
		{"sh scripts/check.shx", false},     // no word boundary
		{"git status", true},
		{"git status --short", true},
		{"git commit -m x", false},
		{"sh scripts/check.sh; rm -rf /", false}, // a chain needs its own exact entry
		{"sh scripts/check.sh && git push", false},
		{"git status | wc -l", false},
		{"go build ./... && go test ./...", true},           // the exact chain is allowed
		{"go build ./... && go test ./... -count=1", false}, // no prefix for chains
		{"go build ./... && go test ./...; rm -rf /", false},
		{"", false},
	}
	for _, c := range cases {
		if got := l.Match(c.command); got != c.want {
			t.Errorf("Match(%q) = %v, want %v", c.command, got, c.want)
		}
	}
}

// TestAddRemove checks the list changes, their persistence, and the refusals
// of empty and duplicate patterns.
func TestAddRemove(t *testing.T) {
	dir := t.TempDir()
	l, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Patterns()) != 0 {
		t.Errorf("a missing file loaded %v, want empty", l.Patterns())
	}
	if err := l.Add("  go test ./...  "); err != nil {
		t.Fatal(err)
	}
	if got := l.Patterns(); len(got) != 1 || got[0] != "go test ./..." {
		t.Fatalf("Patterns() = %v, want the trimmed pattern", got)
	}
	// A duplicate is accepted silently.
	if err := l.Add("go test ./..."); err != nil {
		t.Errorf("Add(duplicate) = %v", err)
	}
	if len(l.Patterns()) != 1 {
		t.Errorf("the duplicate grew the list: %v", l.Patterns())
	}
	if err := l.Add("   "); err == nil {
		t.Error("Add(empty) was accepted")
	}
	// The file carries the list and the version.
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"version": 1`) || !strings.Contains(string(data), "go test ./...") {
		t.Errorf("the file content is wrong: %s", data)
	}
	// A second load sees the pattern.
	l2, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !l2.Match("go test ./... -count=1") {
		t.Error("the reloaded list lost the pattern")
	}
	if err := l2.Remove("go test ./..."); err != nil {
		t.Fatal(err)
	}
	if err := l2.Remove("нет такой"); err == nil {
		t.Error("Remove(unknown) was accepted")
	}
	if len(l2.Patterns()) != 0 {
		t.Errorf("Patterns() after removal = %v", l2.Patterns())
	}
}

// TestLoadBroken checks that a broken or newer-than-supported file is an
// error, never a silent reset.
func TestLoadBroken(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, []byte("{ не json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Error("Load accepted a broken file")
	}
	if err := os.WriteFile(path, []byte(`{"version":99,"patterns":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Error("Load accepted a future version")
	}
}

// TestWrap checks the approval wrapper: allowed commands skip the dialog,
// everything else still asks, and a nil list asks everything.
func TestWrap(t *testing.T) {
	asked := 0
	ask := func(string) (bool, error) { asked++; return true, nil }

	l := New()
	if err := l.Add("git status"); err != nil {
		t.Fatal(err)
	}
	wrapped := Wrap(ask, l)
	if ok, err := wrapped("git status"); !ok || err != nil {
		t.Errorf("wrapped(allowed) = %v, %v", ok, err)
	}
	if asked != 0 {
		t.Errorf("the dialog was asked for an allowed command (%d)", asked)
	}
	if ok, _ := wrapped("git push"); !ok || asked != 1 {
		t.Errorf("wrapped(not allowed) = %v, asked = %d", ok, asked)
	}
	if ok, _ := Wrap(ask, nil)("git status"); !ok {
		t.Error("Wrap with a nil list refused the command")
	}
	if asked != 2 {
		t.Errorf("Wrap with a nil list skipped the dialog (%d)", asked)
	}
	// A nil ask refuses instead of panicking.
	if ok, _ := Wrap(nil, nil)("anything"); ok {
		t.Error("Wrap with a nil ask approved the command")
	}
}
