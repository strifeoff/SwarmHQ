package builtin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteFile(t *testing.T) {
	ws := newWS(t)
	tool := NewWriteFile(ws, 0, nil, "")

	out, err := call(t, tool, `{"path":"src/app/main.go","content":"package main"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "12 байт") || !strings.Contains(out, "src/app/main.go") {
		t.Errorf("output = %q", out)
	}
	data, err := ws.ReadFile("src/app/main.go")
	if err != nil || string(data) != "package main" {
		t.Fatalf("written file = %q, %v", data, err)
	}

	// Overwriting replaces the content.
	if _, err := call(t, tool, `{"path":"src/app/main.go","content":"new"}`); err != nil {
		t.Fatal(err)
	}
	if data, _ := ws.ReadFile("src/app/main.go"); string(data) != "new" {
		t.Errorf("after overwrite = %q", data)
	}
}

func TestWriteFileErrors(t *testing.T) {
	ws := newWS(t)
	tool := NewWriteFile(ws, 20, nil, "")

	for _, args := range []string{
		`{"content":"x"}`,
		`{"path":"a.txt"}`,
		`{"path":"a.txt","content":"` + strings.Repeat("д", 30) + `"}`,
		`{"path":"../escape.txt","content":"x"}`,
		`not json`,
	} {
		if _, err := call(t, tool, args); err == nil {
			t.Errorf("accepted %s", args)
		}
	}
	if _, err := os.Stat(filepath.Join(ws.Root(), "..", "escape.txt")); err == nil {
		t.Error("a file appeared outside the workspace")
	}
}

func TestWriteFileRefusesSymlink(t *testing.T) {
	ws := newWS(t)
	tool := NewWriteFile(ws, 0, nil, "")
	if err := os.Symlink(filepath.Join(ws.Root(), "missing-target.txt"), filepath.Join(ws.Root(), "link.txt")); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	if _, err := call(t, tool, `{"path":"link.txt","content":"x"}`); err == nil {
		t.Error("wrote through a dangling symlink")
	}
	if _, err := os.Stat(filepath.Join(ws.Root(), "missing-target.txt")); err == nil {
		t.Error("the dangling symlink target was created")
	}
}
