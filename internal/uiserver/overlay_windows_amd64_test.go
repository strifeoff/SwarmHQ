package uiserver

import (
	"golang.org/x/sys/windows"
	"os"
	"testing"
	"time"
	"unsafe"
)

func TestDesktopNativeElements(t *testing.T) {
	if os.Getenv("AGENTUM_TEST_OVERLAY") != "1" {
		t.Skip("opt in to a visible test window")
	}
	defer pixels()()
	create := func(className, text string, style uintptr, parent uintptr, x, y, w, h int) uintptr {
		class, _ := windows.UTF16PtrFromString(className)
		title, _ := windows.UTF16PtrFromString(text)
		ex := uintptr(0)
		if parent == 0 {
			ex = 0x08000080
		}
		id, _, _ := userDLL.NewProc("CreateWindowExW").Call(ex, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)), style, uintptr(x), uintptr(y), uintptr(w), uintptr(h), parent, 0, 0, 0)
		if id == 0 {
			t.Fatal("create test window")
		}
		return id
	}
	root := create("STATIC", "Agentum UI test", 0x80c00000, 0, 180, 180, 320, 165)
	defer win("DestroyWindow", root)
	btn := create("BUTTON", "Test agent", 0x50000003, root, 38, 28, 186, 55)
	win("ShowWindow", root, 8)
	var rect [4]int32
	userDLL.NewProc("GetWindowRect").Call(root, uintptr(unsafe.Pointer(&rect)))
	s := screenBounds()
	result := make(chan []uiControl, 1)
	go func() { result <- (windowsScreen{}).controls(t.Context(), windowID{Handle: root, Rect: rect}, s) }()
	for {
		var msg overlayMsg
		for {
			ok, _, _ := userDLL.NewProc("PeekMessageW").Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, 1)
			if ok == 0 {
				break
			}
			userDLL.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&msg)))
		}
		select {
		case items := <-result:
			if len(items) != 1 || items[0].Name != "Test agent" {
				t.Fatal("button not identified", items)
			}
			win("SendMessageW", btn, 0xf5, 0, 0)
			if win("SendMessageW", btn, 0xf0, 0, 0) != 1 {
				t.Fatal("test checkbox did not change")
			}
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// Exercise real HWNDs without moving the mouse, taking a screenshot or
// sending desktop input to the user's applications.
func TestDesktopOverlayNative(t *testing.T) {
	if os.Getenv("AGENTUM_TEST_OVERLAY") != "1" {
		t.Skip("opt in to a visible test panel")
	}
	d := &desktopTool{driver: &screenFixture{}, expires: time.Now().Add(time.Minute)}
	d.monitor.status = screenStatus{Role: "Тест Agentum", Message: "Проверка панели", Width: 800, Height: 600, Serial: 1, X: 285, Y: 230}
	if !activeScreen.CompareAndSwap(nil, d) {
		t.Fatal("busy")
	}
	defer d.stop()
	ready := make(chan uintptr, 1)
	done := make(chan struct{})
	go func() { d.overlay(ready); close(done) }()
	bar := <-ready
	if bar == 0 {
		t.Fatal("overlay initialization failed")
	}
	var affinity uint32
	ok, _, _ := userDLL.NewProc("GetWindowDisplayAffinity").Call(bar, uintptr(unsafe.Pointer(&affinity)))
	if ok == 0 || affinity != 0x11 || win("IsWindowVisible", bar) == 0 {
		t.Fatal("not visible or not excluded", affinity)
	}
	click := func(x uintptr, condition func() bool) {
		t.Helper()
		if win("PostMessageW", bar, 0x202, 0, x|30<<16) == 0 {
			t.Fatal("button event")
		}
		for i := 0; i < 50; i++ {
			time.Sleep(20 * time.Millisecond)
			if condition() {
				return
			}
		}
		t.Fatal("no response", d.snapshot(false))
	}
	time.Sleep(150 * time.Millisecond)
	click(450, func() bool { return d.snapshot(false).Paused })
	click(450, func() bool { return !d.snapshot(false).Paused })
	d.monitor.lock.Lock()
	d.monitor.status.Pending = true
	d.monitor.lock.Unlock()
	time.Sleep(150 * time.Millisecond)
	click(360, func() bool { return !d.snapshot(false).Pending })
	click(550, d.stopped.Load)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("overlay still open")
	}
	if win("IsWindow", bar) != 0 {
		t.Fatal("window leaked")
	}
}
