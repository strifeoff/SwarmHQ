package uiserver

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"golang.org/x/sys/windows"
	"image"
	"image/jpeg"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"
)

type windowsScreen struct{}

func (windowsScreen) geometry() display { defer pixels()(); return screenBounds() }
func (windowsScreen) pointer() (p [2]int32) {
	defer pixels()()
	userDLL.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&p)))
	return
}

func init() { screenFactory = func() screenDriver { return windowsScreen{} } }

var userDLL = windows.NewLazySystemDLL("user32.dll")
var gdiDLL = windows.NewLazySystemDLL("gdi32.dll")

func win(name string, a ...uintptr) uintptr { v, _, _ := userDLL.NewProc(name).Call(a...); return v }
func gdi(name string, a ...uintptr) uintptr { v, _, _ := gdiDLL.NewProc(name).Call(a...); return v }
func screenBounds() display {
	metric := func(k uintptr) int { return int(int32(win("GetSystemMetrics", k))) }
	s := display{left: metric(76), top: metric(77), w: metric(78), h: metric(79)}
	s.width = min(s.w, 1600)
	s.height = max(1, s.h*s.width/max(1, s.w))
	if s.height > 1200 {
		s.height = 1200
		s.width = max(1, s.w*1200/max(1, s.h))
	}
	return s
}
func pixels() func() {
	runtime.LockOSThread()
	prev := win("SetThreadDpiAwarenessContext", ^uintptr(3))
	return func() {
		if prev != 0 {
			win("SetThreadDpiAwarenessContext", prev)
		}
		runtime.UnlockOSThread()
	}
}

var screenErr = errors.New("Windows не предоставила доступ к рабочему столу")

func (windowsScreen) capture() (display, string, error) {
	defer pixels()()
	s := screenBounds()
	if s.w < 1 || s.h < 1 {
		return s, "", screenErr
	}
	dc := win("GetDC", 0)
	if dc == 0 {
		return s, "", screenErr
	}
	defer win("ReleaseDC", 0, dc)
	mem := gdi("CreateCompatibleDC", dc)
	if mem == 0 {
		return s, "", screenErr
	}
	defer gdi("DeleteDC", mem)
	width, height := uintptr(s.width), uintptr(s.height)
	bmp := gdi("CreateCompatibleBitmap", dc, width, height)
	if bmp == 0 {
		return s, "", screenErr
	}
	defer gdi("DeleteObject", bmp)
	prev := gdi("SelectObject", mem, bmp)
	gdi("SetStretchBltMode", mem, 4)
	ok := gdi("StretchBlt", mem, 0, 0, width, height, dc, uintptr(s.left), uintptr(s.top), uintptr(s.w), uintptr(s.h), 0x40CC0020)
	gdi("SelectObject", mem, prev)
	if ok == 0 {
		return s, "", screenErr
	}
	img := image.NewRGBA(image.Rect(0, 0, s.width, s.height))
	info := [11]int32{40, int32(s.width), -int32(s.height), 32<<16 | 1}
	if n, _, _ := gdiDLL.NewProc("GetDIBits").Call(mem, bmp, 0, height, uintptr(unsafe.Pointer(&img.Pix[0])), uintptr(unsafe.Pointer(&info)), 0); n != height {
		return s, "", screenErr
	}
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+2], img.Pix[i+3] = img.Pix[i+2], img.Pix[i], 255
	}
	var b bytes.Buffer
	if e := jpeg.Encode(&b, img, &jpeg.Options{Quality: 84}); e != nil {
		return s, "", e
	}
	return s, "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(b.Bytes()), nil
}
func (windowsScreen) emergency() bool {
	if win("GetAsyncKeyState", 27)&0x8000 != 0 {
		return true
	}
	var point [2]int32
	v, _, _ := userDLL.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&point)))
	return v == 0 || point[0] == 0 && point[1] == 0
}
func agentWindow(hwnd uintptr) bool {
	if hwnd == 0 {
		return true
	}
	root := win("GetAncestor", hwnd, 2)
	var title [512]uint16
	userDLL.NewProc("GetWindowTextW").Call(root, uintptr(unsafe.Pointer(&title[0])), 512)
	return strings.Contains(strings.ToLower(windows.UTF16ToString(title[:])), "agentum")
}

type inputRecord struct {
	Kind, Pad uint32
	Data      [32]byte
}

func sendRecord(records []inputRecord) error {
	if len(records) == 0 {
		return nil
	}
	n, _, _ := userDLL.NewProc("SendInput").Call(uintptr(len(records)), uintptr(unsafe.Pointer(&records[0])), unsafe.Sizeof(records[0]))
	if n != uintptr(len(records)) {
		return screenErr
	}
	return nil
}
func mouse(flags uint32, delta int) inputRecord {
	var r inputRecord
	binary.LittleEndian.PutUint32(r.Data[8:], uint32(delta*120))
	binary.LittleEndian.PutUint32(r.Data[12:], flags)
	return r
}
func (w windowsScreen) input(s display, e inputEvent) error {
	defer pixels()()
	owner := activeScreen.Load()
	if owner == nil || !owner.fresh() {
		return screenErr
	}
	if s != screenBounds() {
		return errors.New("Размер рабочего стола изменился")
	}
	for _, key := range []uintptr{16, 17, 18, 91, 92} {
		if win("GetAsyncKeyState", key)&0x8000 != 0 {
			return errors.New("Отпустите клавиши-модификаторы")
		}
	}
	if e.Action == "type" || e.Action == "key" {
		if agentWindow(win("GetForegroundWindow")) {
			return errors.New("Ввод в Agentum запрещён")
		}
		var events []inputRecord
		add := func(vk, scan uint16, flags uint32) {
			for _, f := range []uint32{flags, flags | 2} {
				r := inputRecord{Kind: 1}
				binary.LittleEndian.PutUint16(r.Data[:], vk)
				binary.LittleEndian.PutUint16(r.Data[2:], scan)
				binary.LittleEndian.PutUint32(r.Data[4:], f)
				events = append(events, r)
			}
		}
		if e.Action == "type" {
			for _, u := range utf16.Encode([]rune(e.Text)) {
				add(0, u, 4)
			}
		} else {
			key := map[string]uint16{"enter": 13, "tab": 9, "escape": 27, "backspace": 8, "left": 37, "up": 38, "right": 39, "down": 40, "space": 32, "home": 36, "end": 35}[strings.ToLower(e.Key)]
			if key == 0 {
				return errors.New("Доступны Enter Tab Escape Backspace Left Up Right Down Space Home End")
			}
			add(key, 0, 0)
		}
		return sendRecord(events)
	}
	move := func(x, y int) error {
		if activeScreen.Load() != owner || !owner.fresh() {
			return screenErr
		}
		xx, yy := s.left+x*s.w/s.width, s.top+y*s.h/s.height
		if agentWindow(win("WindowFromPoint", uintptr(uint32(xx))|uintptr(uint32(yy))<<32)) || win("SetCursorPos", uintptr(xx), uintptr(yy)) == 0 {
			return errors.New("Недоступная область или окно Agentum")
		}
		return nil
	}
	if err := move(e.X, e.Y); err != nil {
		return err
	}
	switch e.Action {
	case "move":
		return nil
	case "right":
		return sendRecord([]inputRecord{mouse(8, 0), mouse(16, 0)})
	case "scroll":
		return sendRecord([]inputRecord{mouse(0x800, e.Delta)})
	case "drag":
		if err := sendRecord([]inputRecord{mouse(2, 0)}); err != nil {
			return err
		}
		defer sendRecord([]inputRecord{mouse(4, 0)})
		prev := w.pointer()
		for i := 1; i <= 16; i++ {
			if w.emergency() || activeScreen.Load() != owner || !owner.fresh() || w.pointer() != prev {
				return screenErr
			}
			if err := move(e.X+(e.ToX-e.X)*i/16, e.Y+(e.ToY-e.Y)*i/16); err != nil {
				return err
			}
			prev = w.pointer()
			time.Sleep(10 * time.Millisecond)
		}
		return nil
	}
	clicks := []inputRecord{mouse(2, 0), mouse(4, 0)}
	if e.Action == "double" {
		clicks = append(clicks, clicks...)
	}
	return sendRecord(clicks)
}
