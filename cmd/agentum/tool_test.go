package main

import (
	"strings"
	"testing"

	"agentum/internal/core"
)

func TestPrinterLayout(t *testing.T) {
	var out strings.Builder
	p := &printer{out: &out}
	if err := p.event(core.StreamEvent{Kind: core.EventText, Text: "раз"}); err != nil {
		t.Fatal(err)
	}
	if err := p.event(core.StreamEvent{Kind: core.EventToolCall, Index: 0, Name: "echo"}); err != nil {
		t.Fatal(err)
	}
	if err := p.event(core.StreamEvent{Kind: core.EventToolCall, Index: 0}); err != nil {
		t.Fatal(err)
	}
	if err := p.event(core.StreamEvent{Kind: core.EventDone, FinishReason: "stop"}); err != nil {
		t.Fatal(err)
	}
	if err := p.finish(); err != nil {
		t.Fatal(err)
	}
	if err := p.finish(); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "раз\n[инструмент] echo\n" {
		t.Errorf("output = %q", got)
	}
}
