package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestContextWindowAndFacts(t *testing.T) {
	l := DefaultRoleLimits()
	msgs := []Message{
		{Role: "system", Content: "system"},
		{Role: "user", Content: "Факт: путь D:/app"},
		{Role: "assistant", Content: strings.Repeat("x", 7000)},
		{Role: "user", Content: "finish"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c", Name: "read_file", Arguments: json.RawMessage("{}")}}},
		{Role: "tool", ToolCallID: "c", Content: "first" + strings.Repeat("ф", 9000) + "last"},
	}
	out, n, shrunk, err := ContextWindow(msgs, nil, l, 2048)
	if err != nil || !shrunk || n >= 2048 || len(out) != 5 || out[0].Content != "system" || !strings.Contains(out[1].Content, "D:/app") || out[2].Content != "finish" {
		t.Fatalf("window len=%d n=%d err=%v", len(out), n, err)
	}
	if out[3].ToolCalls[0].ID != out[4].ToolCallID || !strings.HasSuffix(out[4].Content, "last") || !utf8.ValidString(out[4].Content) || len(msgs[5].Content) != 18009 {
		t.Fatal("broke tool pair or changed original history")
	}
	l.KeepFacts = false
	out, _, _, err = ContextWindow(msgs, nil, l, 2048)
	if err != nil || len(out) != 4 || out[1].Content != "finish" {
		t.Fatal("wrong selection without extracts")
	}
	l.Compress = false
	if _, _, _, err = ContextWindow(msgs, nil, l, 2048); err == nil {
		t.Fatal("silently dropped history")
	}
	l.Compress = true
	if _, _, _, err = ContextWindow([]Message{{Role: "user", Content: strings.Repeat("a", 9000)}}, nil, l, 2048); err == nil {
		t.Fatal("oversized user request silently cut")
	}
	l.Threshold = 80
	msgs = []Message{{Role: "user", Content: "important"}, {Role: "assistant", Content: strings.Repeat("x", 3400)}, {Role: "user", Content: "now"}}
	if _, _, ok, _ := ContextWindow(msgs, nil, l, 1024); !ok {
		t.Fatal("threshold ignored")
	}
	l.Threshold = 90
	if _, _, ok, _ := ContextWindow(msgs, nil, l, 1024); ok {
		t.Fatal("premature compression")
	}
}

func TestRoleGuardAllowsProgress(t *testing.T) {
	p := &fakeProvider{}
	for i := range 18 {
		p.replies = append(p.replies, []StreamEvent{{Kind: EventToolCall, Name: "echo", ID: fmt.Sprint(i), Arguments: fmt.Sprintf(`{"item":%d}`, i)}})
	}
	p.replies = append(p.replies, []StreamEvent{{Kind: EventText, Text: "success"}})
	reg := NewToolRegistry()
	if err := reg.Register(&fakeTool{name: "echo", output: "written"}); err != nil {
		t.Fatal(err)
	}
	s := NewSession(p, "demo").SetTools(reg).SetRoleGuard(DefaultRoleLimits())
	if got, err := s.Run(t.Context(), "run"); err != nil || got != "success" || p.count() != 19 {
		t.Fatal(got, err, p.count())
	}
}

func TestRoleGuardStopsRepeatedErrorAndCycles(t *testing.T) {
	for _, tc := range []struct {
		name  string
		n     int
		bad   bool
		cycle int
	}{{"error", 3, true, 1}, {"same action", 3, false, 1}, {"two steps", 6, false, 2}} {
		t.Run(tc.name, func(t *testing.T) {
			p := &fakeProvider{}
			for i := range 9 {
				p.replies = append(p.replies, []StreamEvent{{Kind: EventToolCall, Name: "echo", ID: fmt.Sprint(i), Arguments: fmt.Sprintf(`{"item":%d}`, i%tc.cycle)}})
			}
			reg := NewToolRegistry()
			tool := &fakeTool{name: "echo", output: "same"}
			if tc.bad {
				tool.err = errors.New("bad input")
			}
			if err := reg.Register(tool); err != nil {
				t.Fatal(err)
			}
			s := NewSession(p, "demo").SetTools(reg).SetRoleGuard(DefaultRoleLimits())
			if _, err := s.Run(t.Context(), "run"); !errors.Is(err, ErrNoProgress) || p.count() != tc.n {
				t.Fatal(err, p.count())
			}
		})
	}
}
