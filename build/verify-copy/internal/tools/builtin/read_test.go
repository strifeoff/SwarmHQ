package builtin

import (
	"strings"
	"testing"
)

func TestReadFile(t *testing.T) {
	ws := newWS(t)
	if err := ws.WriteFile("docs/a.txt", []byte("первая\nвторая\nтретья\nчетвёртая\n")); err != nil {
		t.Fatal(err)
	}
	tool := NewReadFile(ws, 0)

	out, err := call(t, tool, `{"path":"docs/a.txt"}`)
	if err != nil || out != "первая\nвторая\nтретья\nчетвёртая\n" {
		t.Fatalf("full read = %q, %v", out, err)
	}

	out, err = call(t, tool, `{"path":"docs/a.txt","start_line":2,"end_line":3}`)
	if err != nil || out != "вторая\nтретья\n" {
		t.Fatalf("range read = %q, %v", out, err)
	}

	// An end line past the file is clamped; an open start counts from 1.
	out, err = call(t, tool, `{"path":"docs/a.txt","start_line":3}`)
	if err != nil || out != "третья\nчетвёртая\n" {
		t.Fatalf("open-ended read = %q, %v", out, err)
	}
	out, err = call(t, tool, `{"path":"docs/a.txt","end_line":2}`)
	if err != nil || out != "первая\nвторая\n" {
		t.Fatalf("open-start read = %q, %v", out, err)
	}
}

func TestReadFileLimits(t *testing.T) {
	ws := newWS(t)
	big := strings.Repeat("строка данных\n", 100) // 1400 bytes
	if err := ws.WriteFile("big.txt", []byte(big)); err != nil {
		t.Fatal(err)
	}
	tool := NewReadFile(ws, 100)

	_, err := call(t, tool, `{"path":"big.txt"}`)
	if err == nil || !strings.Contains(err.Error(), "start_line") {
		t.Errorf("oversized read without a range = %v, want a limit hint", err)
	}
	// A range whose slice still exceeds the limit is truncated on a line
	// boundary with a visible marker.
	out, err := call(t, tool, `{"path":"big.txt","start_line":1,"end_line":100}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "превышен лимит") {
		t.Errorf("truncated output lacks the marker: %q", out)
	}
	if len(out) > 200 {
		t.Errorf("truncated output is %d bytes, want around the 100 byte limit", len(out))
	}
	if !strings.HasSuffix(out, "\n") {
		t.Errorf("truncated output does not end on a line boundary: %q", out)
	}
}

func TestReadFileErrors(t *testing.T) {
	ws := newWS(t)
	if err := ws.WriteFile("dir/keep.txt", []byte("x")); err != nil {
		t.Fatal(err)
	}
	tool := NewReadFile(ws, 0)

	for _, args := range []string{
		`{"path":"missing.txt"}`,
		`{"path":"dir"}`,
		`{}`,
		`{"path":"dir/keep.txt","start_line":0,"end_line":-1}`,
		`{"path":"dir/keep.txt","start_line":5,"end_line":2}`,
		`{"path":"dir/keep.txt","start_line":9}`,
		`not json`,
	} {
		if _, err := call(t, tool, args); err == nil {
			t.Errorf("accepted %s", args)
		}
	}
}

func TestReadFileEscape(t *testing.T) {
	ws := newWS(t)
	tool := NewReadFile(ws, 0)
	if _, err := call(t, tool, `{"path":"../secret.txt"}`); err == nil {
		t.Error("read outside the workspace")
	}
}
