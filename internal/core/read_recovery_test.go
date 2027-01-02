package core

import (
	"fmt"
	"testing"
)

func TestReadLoopFinalTurn(t *testing.T) {
	for _, exhausted := range []bool{false, true} {
		p := &fakeProvider{}
		n := 3
		if exhausted {
			n = 1
		}
		for i := range n {
			p.replies = append(p.replies, []StreamEvent{{Kind: EventToolCall, Name: "echo", ID: fmt.Sprint(i), Arguments: "{}"}})
		}
		p.replies = append(p.replies, []StreamEvent{{Kind: EventText, Text: "partial"}})
		reg := NewToolRegistry()
		if err := reg.Register(&fakeTool{name: "echo", output: "unchanged"}); err != nil {
			t.Fatal(err)
		}
		s := NewSession(p, "demo").SetTools(reg).SetRoleGuard(DefaultRoleLimits())
		notices := 0
		s.FinishReadLoop(func() bool { return exhausted }, func() { notices++ })
		if got, err := s.Run(t.Context(), "read"); err != nil || got != "partial" || notices != 1 || p.count() != n+1 {
			t.Fatal(err, got, p.count(), notices)
		}
	}
}
