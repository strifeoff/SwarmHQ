package uiserver

import (
	"agentum/internal/core"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

type textScreen struct{ uiFake }

func (f *textScreen) geometry() display                 { return display{width: 100, height: 100} }
func (f *textScreen) capture() (display, string, error) { panic("UIA attempted to capture the screen") }
func TestDesktopUIAPause(t *testing.T) {
	f := &textScreen{}
	f.w.Handle = 1
	f.item = uiControl{Name: "Test", X: 11, Y: 22}
	d := &desktopTool{mode: "uia", driver: f, expires: time.Now().Add(time.Minute)}
	defer d.stop()
	run := func(args string) error { _, err := d.Run(t.Context(), []byte(args)); return err }
	shot := func() {
		if err := run(`{"action":"screenshot"}`); err != nil {
			t.Fatal(err)
		}
	}
	click := func() error { return run(fmt.Sprintf(`{"action":"click","element":1,"frame":%q}`, d.frame)) }
	shot()
	if run(fmt.Sprintf(`{"action":"click","x":11,"y":22,"frame":%q}`, d.frame)) == nil {
		t.Fatal("blind click")
	}
	shot()
	d.command("pause", 0, false)
	d.command("resume", 0, false)
	if click() == nil {
		t.Fatal("stale frame")
	}
	shot()
	if err := click(); err != nil || f.actions != 1 {
		t.Fatal(err, f.actions)
	}
	d.watch = true
	shot()
	frame := d.frame
	done := make(chan error, 1)
	go func() { done <- run(fmt.Sprintf(`{"action":"click","element":1,"frame":%q}`, frame)) }()
	for i := 0; i < 100 && !d.snapshot(false).Pending; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	s := d.snapshot(true)
	if !s.Pending || s.Preview != "" {
		t.Fatal(s)
	}
	if _, err := d.command("approve", s.Serial-1, false); err == nil {
		t.Fatal("stale approval")
	}
	if _, err := d.command("approve", s.Serial, false); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || f.actions != 2 {
		t.Fatal(err, f.actions)
	}
}

type plainModel struct {
	core.Provider
	calls int
}

func (m *plainModel) ChatStream(_ context.Context, _ string, msgs []core.Message, tools []core.ToolSpec, emit func(core.StreamEvent) error) error {
	m.calls++
	if len(tools) > 0 {
		panic("native tools sent")
	}
	for _, msg := range msgs {
		if len(msg.Images) != 0 || msg.Role == "tool" || len(msg.ToolCalls) > 0 {
			panic("leak to text model")
		}
	}
	answer := "done"
	if m.calls == 1 {
		answer = `{"computer":{"action":"screenshot"}}`
	}
	if m.calls == 2 {
		text := msgs[len(msgs)-1].Content
		if !strings.Contains(text, "fixture button") {
			panic("no description")
		}
		_, tail, _ := strings.Cut(text, "frame=")
		frame, _, _ := strings.Cut(tail, ",")
		answer = fmt.Sprintf(`{"computer":{"action":"click","x":12,"y":34,"frame":%q}}`, frame)
	}
	return emit(core.StreamEvent{Kind: core.EventText, Text: answer})
}
func TestDesktopJSONHelper(t *testing.T) {
	f := &screenFixture{}
	d := &desktopTool{mode: "helper", driver: f, expires: time.Now().Add(time.Minute), see: func(ctx context.Context, url string) (string, error) {
		if !strings.Contains(url, "base64,fixture") {
			t.Fatal("missing frame")
		}
		return "fixture button", nil
	}}
	defer d.stop()
	tools := core.NewToolRegistry()
	if err := tools.Register(d); err != nil {
		t.Fatal(err)
	}
	s := core.NewSession(desktopJSON{&plainModel{}}, "demo").SetTools(tools)
	if out, err := s.Run(t.Context(), "test"); err != nil || out != "done" || f.actions != 1 {
		t.Fatal(err, out, f.actions)
	}
	if d.snapshot(false).Preview != "" || d.snapshot(true).Preview == "" {
		t.Fatal("preview not gated")
	}
	d.stop()
	if d.snapshot(true).Preview != "" {
		t.Fatal("preview retained")
	}
}
