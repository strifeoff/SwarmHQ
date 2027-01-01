package uiserver

import (
	"context"
	"testing"
	"time"
)

type uiFake struct {
	screenFixture
	w     windowID
	item  uiControl
	event inputEvent
}

func (f *uiFake) foreground() windowID                                    { return f.w }
func (f *uiFake) controls(context.Context, windowID, display) []uiControl { return []uiControl{f.item} }
func (f *uiFake) input(s display, e inputEvent) error                     { f.event = e; f.actions++; return nil }
func TestDesktopControlDrift(t *testing.T) {
	f := &uiFake{w: windowID{Handle: 1}, item: uiControl{Name: "Готово", X: 44, Y: 52}}
	d := &desktopTool{driver: f, expires: time.Now().Add(time.Minute), window: f.w, controls: []uiControl{f.item}, last: display{width: 100, height: 100}}
	defer d.stop()
	click := func() error {
		d.frame = "a"
		d.until = d.expires
		_, err := d.Run(t.Context(), []byte(`{"action":"click","element":1,"frame":"a"}`))
		return err
	}
	if err := click(); err != nil || f.event.X != 44 || f.event.Y != 52 {
		t.Fatal(err, f.event)
	}
	f.w.Handle++
	if click() == nil {
		t.Fatal("changed window")
	}
	f.w = d.window
	f.item.Name = "Удалить"
	if click() == nil || f.actions != 1 {
		t.Fatal("changed button")
	}
}
