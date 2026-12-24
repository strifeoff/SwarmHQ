package builtin

import (
	"strings"
	"testing"
)

func TestListDir(t *testing.T) {
	ws := newWS(t)
	for name, body := range map[string]string{
		"a.txt":          "AAA",
		"sub/b.txt":      "B",
		"sub/deep/c.txt": "CCC",
	} {
		if err := ws.WriteFile(name, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	tool := NewListDir(ws, 0)

	out, err := call(t, tool, `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "a.txt (3 байт)") || !strings.Contains(out, "sub/") {
		t.Errorf("flat listing = %q", out)
	}
	if strings.Contains(out, "sub/b.txt") {
		t.Errorf("flat listing recursed: %q", out)
	}

	out, err = call(t, tool, `{"recursive":true}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"a.txt (3 байт)", "sub/", "sub/b.txt (1 байт)", "sub/deep/c.txt (3 байт)"} {
		if !strings.Contains(out, want) {
			t.Errorf("recursive listing missing %q:\n%s", want, out)
		}
	}

	out, err = call(t, tool, `{"path":"sub","recursive":true}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "b.txt") || !strings.Contains(out, "deep/c.txt") || strings.Contains(out, "a.txt") {
		t.Errorf("subtree listing = %q", out)
	}
}

func TestListDirEmptyAndMissing(t *testing.T) {
	ws := newWS(t)
	tool := NewListDir(ws, 0)
	if err := ws.WriteFile("empty/.keep", nil); err != nil {
		t.Fatal(err)
	}
	// .keep is a file, so the directory is not empty; a truly empty one:
	out, err := call(t, tool, `{"path":"."}`)
	if err != nil || !strings.Contains(out, "empty/") {
		t.Errorf("root listing = %q, %v", out, err)
	}
	if _, err := call(t, tool, `{"path":"nope"}`); err == nil {
		t.Error("listed a missing directory")
	}
}

func TestListDirLimit(t *testing.T) {
	ws := newWS(t)
	for i := 0; i < 10; i++ {
		name := string(rune('a'+i)) + ".txt"
		if err := ws.WriteFile(name, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	tool := NewListDir(ws, 3)
	out, err := call(t, tool, `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "лимит") {
		t.Errorf("listing lacks the limit marker: %q", out)
	}
	if lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n"); len(lines) != 4 {
		t.Errorf("listing has %d lines, want 3 entries plus the marker:\n%s", len(lines), out)
	}
}
