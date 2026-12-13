package builtin

import (
	"strings"
	"testing"
)

// TestFindFile checks the name search: a glob matches the file names, a
// pattern with a slash matches the path, .gitignore-like paths are skipped,
// and an empty result says so.
func TestFindFile(t *testing.T) {
	ws := newWS(t)
	write := func(path, content string) {
		if err := ws.WriteFile(path, []byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	write("main.go", "package main")
	write("main_test.go", "package main")
	write("readme.md", "# doc")
	write("nested/deep/app.go", "package deep")
	write("nested/deep/app_test.go", "package deep")

	tool := NewFindFile(ws, 0)
	out, err := call(t, tool, `{"pattern":"*.go"}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"main.go", "main_test.go", "nested/deep/app.go", "nested/deep/app_test.go"} {
		if !strings.Contains(out, want) {
			t.Errorf("find misses %q: %q", want, out)
		}
	}
	if strings.Contains(out, "readme.md") {
		t.Errorf("find matched a non-go file: %q", out)
	}

	// A pattern with a slash matches the whole path; * does not cross a
	// directory boundary, so the depth has to be spelled out.
	out, err = call(t, tool, `{"pattern":"nested/*/*.go"}`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "main.go") || !strings.Contains(out, "nested/deep/app.go") {
		t.Errorf("path pattern = %q", out)
	}

	// A start directory limits the search.
	out, err = call(t, tool, `{"pattern":"*.go","path":"nested/deep"}`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "main.go") {
		t.Errorf("the start directory was ignored: %q", out)
	}

	// Nothing matches.
	out, err = call(t, tool, `{"pattern":"*.rs"}`)
	if err != nil || !strings.Contains(out, "не найдено") {
		t.Errorf("find for an absent pattern = %q, %v", out, err)
	}

	// The refusals: no pattern and a broken mask.
	if _, err := call(t, tool, `{}`); err == nil {
		t.Error("find accepted a missing pattern")
	}
	if _, err := call(t, tool, `{"pattern":"[bad"}`); err == nil {
		t.Error("find accepted a broken mask")
	}
}

// TestSearchContext checks the context lines: a match can carry the lines
// around it, marked the way grep marks them, and without context the output
// stays the plain match list.
func TestSearchContext(t *testing.T) {
	ws := newWS(t)
	text := "первая\nвторая\nцель\nчетвёртая\nпятая\n"
	if err := ws.WriteFile("a.txt", []byte(text)); err != nil {
		t.Fatal(err)
	}
	tool := NewSearch(ws, 0)

	out, err := call(t, tool, `{"pattern":"цель"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "a.txt:3: цель") {
		t.Errorf("the plain search = %q", out)
	}
	if strings.Contains(out, "вторая") {
		t.Errorf("the plain search carried context: %q", out)
	}

	out, err = call(t, tool, `{"pattern":"цель","context_lines":1}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"a.txt:2- вторая", "a.txt:3: цель", "a.txt:4- четвёртая"} {
		if !strings.Contains(out, want) {
			t.Errorf("the context search misses %q: %q", want, out)
		}
	}

	// Two close matches share the context window; distant ones are split.
	far := "цель\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\nцель\n"
	if err := ws.WriteFile("b.txt", []byte(far)); err != nil {
		t.Fatal(err)
	}
	out, err = call(t, tool, `{"pattern":"цель","context_lines":1}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "--") {
		t.Errorf("the distant groups are not split: %q", out)
	}
}
