package automation

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDraftCopyAndReviseAfterInterruptions(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.ts"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	j := Job{ID: "test", Version: 66, State: "needs_revision", Spec: Spec{Mode: Developer, Pipeline: "initial", Goal: "game"},
		Sources: []Source{{Path: "main.ts", Text: "original"}},
		Tasks: []Task{
			{Assignment: Assignment{ID: "c"}, Kind: "work", State: "done", Attempts: make([]Attempt, 13), Changes: []Change{{"main.ts", "first"}, {"src/piece.ts", "piece"}}},
			{Assignment: Assignment{ID: "review"}, Kind: "review", State: "done"},
		}}
	c := &Controller{root: dir, jobs: map[string]Job{j.ID: j}}
	view, err := c.ChatView(j.ID)
	if err != nil || strings.Join(view.ExportFiles, ",") != "main.ts,src/piece.ts" {
		t.Fatal(view.ExportFiles, err)
	}
	if _, err = c.Archive(j.ID); !errors.Is(err, conflict) {
		t.Fatal("draft released")
	}
	data, err := c.Draft(j.ID, j.Version)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) != 4 {
		t.Fatal("bad draft ZIP", err)
	}
	if _, err = c.SaveCopy(j.ID, 65); !errors.Is(err, conflict) {
		t.Fatal("stale version")
	}
	dest, err := c.SaveCopy(j.ID, 66)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{filepath.Join(dir, "main.ts"): "original", filepath.Join(dest, "main.ts"): "first", filepath.Join(dest, "src", "piece.ts"): "piece"} {
		body, e := os.ReadFile(name)
		if e != nil || string(body) != want {
			t.Fatal(name, e)
		}
	}
	if c.jobs[j.ID].State != "needs_revision" {
		t.Fatal("unexpected approval")
	}
	if second, err := c.SaveCopy(j.ID, 66); err != nil || second != dest {
		t.Fatal("duplicate export", second, err)
	}
	if err := os.WriteFile(filepath.Join(dest, "main.ts"), []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	if second, err := c.SaveCopy(j.ID, 66); err != nil || second == dest {
		t.Fatal("reused edited export", second, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "main.ts")); string(b) != "edited" {
		t.Fatal("overwrote edits")
	}
	if err = c.control(&j, Request{Action: "revise", Value: "fix"}); err != nil {
		t.Fatal(err)
	}
	task := &j.Tasks[0]
	if task.RetryFrom != 13 || len(task.Changes) != 2 || !strings.Contains(buildCall(j, *task, Placement{}, Catalog{}).Prompt, "previous_files") {
		t.Fatal("lost prior work")
	}
	if err = validateAnswer(&j, task, `{"result":"ok","changes":[{"path":"main.ts","content":"fixed"}]}`); err != nil {
		t.Fatal(err)
	}
	if files := candidateFiles(j); files["main.ts"] != "fixed" || files["src/piece.ts"] != "piece" {
		t.Fatal(files)
	}
}

func TestDraftRejectsUnsafePaths(t *testing.T) {
	for _, name := range []string{"../bad.ts", "C:/file.ts", ".agentum/dialogs.json", "src/../../oops.ts"} {
		j := Job{ID: "test", Version: 1, State: "needs_revision", Spec: Spec{Mode: Developer}, Tasks: []Task{{Kind: "work", State: "done", Changes: []Change{{name, "bad"}}}}}
		c := &Controller{root: t.TempDir(), jobs: map[string]Job{"test": j}}
		if _, e := c.SaveCopy("test", 1); e == nil {
			t.Fatal(name)
		}
		if _, e := c.Draft("test", 1); e == nil {
			t.Fatal(name)
		}
	}
}
