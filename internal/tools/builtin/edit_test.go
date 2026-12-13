package builtin

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"agentum/internal/agentlog"
)

// TestEditFile checks the surgical edit: one match is replaced, zero matches
// and several matches are refused, replace_all takes them all, and an empty
// new_text deletes the fragment.
func TestEditFile(t *testing.T) {
	ws := newWS(t)
	tool := NewEditFile(ws, 0, nil, "")
	if err := ws.WriteFile("a.txt", []byte("раз\nдва\nтри\n")); err != nil {
		t.Fatal(err)
	}
	out, err := call(t, tool, `{"path":"a.txt","old_text":"два","new_text":"ДВА"}`)
	if err != nil || !strings.Contains(out, "заменено фрагментов: 1") {
		t.Fatalf("edit = %q, %v", out, err)
	}
	data, err := ws.ReadFile("a.txt")
	if err != nil || string(data) != "раз\nДВА\nтри\n" {
		t.Errorf("the file = %q, %v", data, err)
	}

	// No match is an error naming the file.
	if _, err := call(t, tool, `{"path":"a.txt","old_text":"нет","new_text":"x"}`); err == nil || !strings.Contains(err.Error(), "a.txt") {
		t.Errorf("edit without a match = %v", err)
	}
	// Several matches are refused unless replace_all is set.
	if err := ws.WriteFile("b.txt", []byte("один\nдва\nдва\nтри\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, tool, `{"path":"b.txt","old_text":"два","new_text":"X"}`); err == nil {
		t.Error("edit accepted an ambiguous fragment")
	}
	out, err = call(t, tool, `{"path":"b.txt","old_text":"два","new_text":"X","replace_all":true}`)
	if err != nil || !strings.Contains(out, "заменено фрагментов: 2") {
		t.Fatalf("replace_all = %q, %v", out, err)
	}
	data, _ = ws.ReadFile("b.txt")
	if string(data) != "один\nX\nX\nтри\n" {
		t.Errorf("the file after replace_all = %q", data)
	}
	// An empty new_text deletes the fragment.
	if _, err := call(t, tool, `{"path":"a.txt","old_text":"ДВА\n","new_text":""}`); err != nil {
		t.Fatal(err)
	}
	data, _ = ws.ReadFile("a.txt")
	if string(data) != "раз\nтри\n" {
		t.Errorf("the file after deletion = %q", data)
	}
	// The refusals: a missing argument, an empty old_text, a directory.
	if _, err := call(t, tool, `{"path":"a.txt"}`); err == nil {
		t.Error("edit accepted a missing old_text")
	}
	if _, err := call(t, tool, `{"path":"a.txt","old_text":"","new_text":"x"}`); err == nil {
		t.Error("edit accepted an empty old_text")
	}
	if _, err := call(t, tool, `{"path":".","old_text":"x","new_text":"y"}`); err == nil {
		t.Error("edit accepted a directory")
	}
}

// TestEditFileDiff checks that the change reaches the journal as a diff.
func TestEditFileDiff(t *testing.T) {
	ws := newWS(t)
	journal := agentlog.NewJournal(0)
	tool := NewEditFile(ws, 0, journal, "разработчик")
	if err := ws.WriteFile("a.txt", []byte("раз\nдва\nтри\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, tool, `{"path":"a.txt","old_text":"два","new_text":"ДВА"}`); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, ev := range journal.Snapshot() {
		if ev.Kind != agentlog.KindFileDiff {
			continue
		}
		if ev.Slot != "разработчик" || ev.Payload["path"] != "a.txt" {
			continue
		}
		text := ev.Payload["diff"]
		if !strings.Contains(text, "-два") || !strings.Contains(text, "+ДВА") {
			t.Errorf("the diff = %q", text)
		}
		found = true
	}
	if !found {
		t.Error("the journal misses the file_diff event")
	}
	// write_file records its diff too.
	writeTool := NewWriteFile(ws, 0, journal, "")
	if _, err := call(t, writeTool, `{"path":"c.txt","content":"новый\n"}`); err != nil {
		t.Fatal(err)
	}
	var created bool
	for _, ev := range journal.Snapshot() {
		if ev.Kind == agentlog.KindFileDiff && ev.Payload["path"] == "c.txt" && strings.Contains(ev.Payload["diff"], "+новый") {
			created = true
		}
	}
	if !created {
		t.Error("the journal misses the creation diff")
	}
}

// TestEditFileJSON keeps the argument decoding honest.
func TestEditFileJSON(t *testing.T) {
	tool := NewEditFile(newWS(t), 0, nil, "")
	if tool.Name() != "edit_file" {
		t.Errorf("Name() = %q", tool.Name())
	}
	schema, ok := tool.Parameters()["properties"].(map[string]any)
	if !ok || schema["old_text"] == nil || schema["new_text"] == nil {
		t.Errorf("Parameters() = %v", tool.Parameters())
	}
	var raw json.RawMessage = json.RawMessage(`{"path":5}`)
	if _, err := tool.Run(context.Background(), raw); err == nil {
		t.Error("edit accepted a broken path")
	}
}
