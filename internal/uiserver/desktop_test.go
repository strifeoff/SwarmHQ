package uiserver

import (
	"agentum/internal/core"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

type screenFixture struct {
	core.Provider
	round, actions int
	frame          string
}

func (f *screenFixture) capture() (display, string, error) {
	return display{width: 100, height: 100}, "data:image/jpeg;base64,fixture", nil
}
func (f *screenFixture) input(s display, e inputEvent) error { f.actions++; return nil }
func (f *screenFixture) emergency() bool                     { return false }
func (f *screenFixture) ChatStream(_ context.Context, _ string, m []core.Message, _ []core.ToolSpec, emit func(core.StreamEvent) error) error {
	f.round++
	last := m[len(m)-1]
	if f.round == 2 && len(last.Images) != 1 {
		panic("frame missing")
	}
	if f.round == 3 {
		return emit(core.StreamEvent{Kind: core.EventText, Text: "ok"})
	}
	args := `{"action":"screenshot"}`
	if f.round == 2 {
		f.frame = strings.Split(strings.TrimPrefix(m[len(m)-2].Content, "frame="), ",")[0]
		args = fmt.Sprintf(`{"action":"click","x":40,"y":22,"frame":%q}`, f.frame)
	}
	return emit(core.StreamEvent{Kind: core.EventToolCall, ID: strings.Repeat("x", f.round), Name: "computer", Arguments: args})
}
func TestDesktopFrameOnce(t *testing.T) {
	f := &screenFixture{}
	d := &desktopTool{driver: f, expires: time.Now().Add(time.Minute)}
	defer d.stop()
	tools := core.NewToolRegistry()
	if err := tools.Register(d); err != nil {
		t.Fatal(err)
	}
	s := core.NewSession(f, "demo").SetTools(tools)
	if out, e := s.Run(t.Context(), "test"); e != nil || out != "ok" || f.actions != 1 {
		t.Fatal(out, e, f.actions)
	}
	for _, m := range s.History() {
		if len(m.Images) != 0 {
			t.Fatal("retained frame")
		}
	}
	if _, e := d.Run(t.Context(), []byte(fmt.Sprintf(`{"action":"click","x":40,"y":22,"frame":%q}`, f.frame))); e == nil {
		t.Fatal("replayed input")
	}
	d.stop()
	if _, e := d.Run(t.Context(), []byte(`{"action":"screenshot"}`)); e == nil {
		t.Fatal("revocation")
	}
}
