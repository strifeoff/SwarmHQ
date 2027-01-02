package uiserver

import (
	"fmt"
	"golang.org/x/sys/windows"
	"time"
	"unsafe"
)

// All HWNDs and GDI resources belong to the same DPI-aware message thread.
// Only the toolbar accepts input. Neither the pointer nor the border takes focus.
func init() {
	startOverlay = func(d *desktopTool) error {
		ready := make(chan uintptr, 1)
		go d.overlay(ready)
		if <-ready == 0 {
			return screenErr
		}
		return nil
	}
}

type overlayMsg struct {
	window         uintptr
	id             uint32
	wparam, lparam uintptr
	time           uint32
	x, y           int32
	private        uint32
}
type overlayRect [4]int32

func overlayFill(dc uintptr, x, y, w, h int, color uintptr) {
	r := overlayRect{int32(x), int32(y), int32(x + w), int32(y + h)}
	brush := gdi("CreateSolidBrush", color)
	userDLL.NewProc("FillRect").Call(dc, uintptr(unsafe.Pointer(&r)), brush)
	gdi("DeleteObject", brush)
}
func overlayText(dc uintptr, x, y, w int, color uintptr, text string) {
	label, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	r := overlayRect{int32(x), int32(y), int32(x + w), int32(y + 21)}
	gdi("SetTextColor", dc, color)
	userDLL.NewProc("DrawTextW").Call(dc, uintptr(unsafe.Pointer(label)), 0xffffffff, uintptr(unsafe.Pointer(&r)), 0x8824)
}
func paintOverlay(h uintptr, w, height int, font uintptr, draw func(uintptr)) {
	dst := win("GetDC", h)
	if dst == 0 {
		return
	}
	defer win("ReleaseDC", h, dst)
	dc := gdi("CreateCompatibleDC", dst)
	defer gdi("DeleteDC", dc)
	bmp := gdi("CreateCompatibleBitmap", dst, uintptr(w), uintptr(height))
	defer gdi("DeleteObject", bmp)
	if dc == 0 || bmp == 0 {
		return
	}
	prev := gdi("SelectObject", dc, bmp)
	prevFont := gdi("SelectObject", dc, font)
	gdi("SetBkMode", dc, 1)
	draw(dc)
	gdi("BitBlt", dst, 0, 0, uintptr(w), uintptr(height), dc, 0, 0, 0xcc0020)
	gdi("SelectObject", dc, prevFont)
	gdi("SelectObject", dc, prev)
}

const barW, barH = 604, 70
const colorKey = 0x010101

func (d *desktopTool) overlay(ready chan<- uintptr) {
	defer pixels()()
	var handles []uintptr
	defer func() {
		for _, h := range handles {
			win("DestroyWindow", h)
		}
	}()
	create := func(x, y, w, h int, interactive bool) uintptr {
		ex := uintptr(0x08080088) // NOACTIVATE | LAYERED | TOOLWINDOW | TOPMOST
		if !interactive {
			ex |= 0x20
		}
		class, _ := windows.UTF16PtrFromString("STATIC")
		title, _ := windows.UTF16PtrFromString("Agentum")
		id, _, _ := userDLL.NewProc("CreateWindowExW").Call(ex, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)), 0x80000100, uintptr(x), uintptr(y), uintptr(w), uintptr(h), 0, 0, 0, 0)
		if id == 0 {
			return 0
		}
		handles = append(handles, id)
		if win("SetLayeredWindowAttributes", id, colorKey, 255, 1) == 0 || win("SetWindowDisplayAffinity", id, 0x11) == 0 {
			return 0
		}
		win("ShowWindow", id, 8)
		return id
	}
	s := screenBounds()
	primaryW, primaryH := int(win("GetSystemMetrics", 0)), int(win("GetSystemMetrics", 1))
	bx, by := (primaryW-barW)/2, 14
	bar := create(bx, by, barW, barH, true)
	marker := create(bx, by, 164, 92, false)
	if bar == 0 || marker == 0 {
		ready <- 0
		return
	}
	edges := [][4]int{{s.left, s.top, s.w, 3}, {s.left, s.top + s.h - 3, s.w, 3}, {s.left, s.top, 3, s.h}, {s.left + s.w - 3, s.top, 3, s.h}}
	for _, r := range edges {
		if create(r[0], r[1], r[2], r[3], false) == 0 {
			ready <- 0
			return
		}
	}
	face, _ := windows.UTF16PtrFromString("Segoe UI")
	font, _, _ := gdiDLL.NewProc("CreateFontW").Call(17, 0, 0, 0, 550, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(face)))
	defer gdi("DeleteObject", font)
	ticker := time.NewTicker(32 * time.Millisecond)
	defer ticker.Stop()
	px, py := primaryW/2, primaryH/2
	var shown screenStatus
	var lastColor uintptr
	var pulse time.Time
	height := barH
	canApprove := false
	ready <- bar
	for now := range ticker.C {
		if d.stopped.Load() || activeScreen.Load() != d {
			return
		}
		var msg overlayMsg
		for {
			ok, _, _ := userDLL.NewProc("PeekMessageW").Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, 1)
			if ok == 0 {
				break
			}
			if msg.window == bar && msg.id == 0x202 {
				x, y := int(msg.lparam&65535), int(msg.lparam>>16&65535)
				if y >= 14 && y <= 56 {
					switch {
					case x >= 518 && x < 596:
						d.stop()
						return
					case x >= 428 && x < 512:
						action := "pause"
						if shown.Paused {
							action = "resume"
						}
						d.command(action, 0, false)
					case x >= 322 && x < 422 && shown.Pending && canApprove:
						d.command("approve", shown.Serial, false)
					}
				}
			}
			userDLL.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&msg)))
		}
		status := d.snapshot(false)
		color := uintptr(0xff9b54)
		switch status.Phase {
		case "thinking":
			color = 0xff91ba
		case "acting":
			color = 0xa7dd48
		case "pause", "confirm":
			color = 0x48cafa
		case "error":
			color = 0x7272fa
		}
		if color != lastColor {
			for i, r := range edges {
				h := handles[2+i]
				dc := win("GetDC", h)
				overlayFill(dc, 0, 0, r[2], r[3], color)
				win("ReleaseDC", h, dc)
			}
			lastColor = color
		}
		if status.Serial != shown.Serial || status.Phase == "acting" && shown.Phase != "acting" {
			pulse = now
		}
		shown = status
		if status.Width > 0 && status.X >= 0 && status.Y >= 0 && status.Serial != 0 {
			tx, ty := s.left+status.X*s.w/status.Width, s.top+status.Y*s.h/status.Height
			if tx >= bx-10 && tx <= bx+barW+10 && ty >= by-10 && ty <= by+barH+10 {
				by = primaryH - barH - by
				win("SetWindowPos", bar, ^uintptr(0), uintptr(bx), uintptr(by), 0, 0, 0x11)
			}
			px += (tx - px) * 2 / 3
			py += (ty - py) * 2 / 3
			if tx-px <= 1 && tx-px >= -1 {
				px = tx
			}
			if ty-py <= 1 && ty-py >= -1 {
				py = ty
			}
		}

		win("SetWindowPos", marker, ^uintptr(0), uintptr(px-34), uintptr(py-34), 0, 0, 0x11)
		paintOverlay(marker, 164, 92, font, func(dc uintptr) {
			overlayFill(dc, 0, 0, 164, 92, colorKey)
			if status.Paused {
				return
			}
			pen := gdi("CreatePen", 0, 2, color)
			oldPen := gdi("SelectObject", dc, pen)
			oldBrush := gdi("SelectObject", dc, gdi("GetStockObject", 5))
			radius := uintptr(13)
			if age := now.Sub(pulse); age < 600*time.Millisecond {
				radius += uintptr(age.Milliseconds() / 32)
			}
			gdi("Ellipse", dc, 34-radius, 34-radius, 35+radius, 35+radius)
			brush := gdi("CreateSolidBrush", color)
			gdi("SelectObject", dc, brush)
			shape := [7][2]int32{{34, 34}, {38, 57}, {43, 51}, {49, 60}, {53, 57}, {47, 48}, {55, 47}}
			gdiDLL.NewProc("Polygon").Call(dc, uintptr(unsafe.Pointer(&shape)), 7)
			gdi("SelectObject", dc, oldBrush)
			gdi("SelectObject", dc, oldPen)
			gdi("DeleteObject", brush)
			gdi("DeleteObject", pen)
			overlayFill(dc, 55, 55, 108, 25, 0x281e19)
			overlayText(dc, 61, 57, 96, color, status.Role)
		})
		// Show the actual proposed input, never just a truncated prefix.
		var lines []string
		if status.Pending && status.Detail != "" {
			for text := []rune(status.Detail); len(text) > 0; {
				n := min(32, len(text))
				lines = append(lines, string(text[:n]))
				text = text[n:]
			}
		}
		nextHeight := barH + 21*len(lines)
		canApprove = nextHeight <= primaryH-28
		if !canApprove {
			nextHeight = barH
			lines = nil
		}
		if nextHeight != height {
			height = nextHeight
			by = 14
			win("SetWindowPos", bar, ^uintptr(0), uintptr(bx), uintptr(by), barW, uintptr(height), 0x10)
		}
		paintOverlay(bar, barW, height, font, func(dc uintptr) {
			overlayFill(dc, 0, 0, barW, height, 0x281e19)
			overlayFill(dc, 0, 0, 4, height, color)
			overlayText(dc, 16, 10, 296, color, fmt.Sprintf("Agentum  ·  %s  ·  %d", status.Role, status.Steps))
			message := status.Message
			for i, line := range lines {
				overlayText(dc, 16, barH+i*21, barW-32, 0xfbfafa, line)
			}
			overlayText(dc, 16, 37, 296, 0xfbfafa, message)
			button := func(x, w int, c uintptr, text string) {
				overlayFill(dc, x, 14, w, 42, c)
				overlayText(dc, x+9, 24, w-12, 0xffffff, text)
			}
			if status.Pending && canApprove {
				button(322, 100, 0x706321, "Разрешить")
			} else if status.Pending {
				overlayText(dc, 322, 24, 100, color, "См. чат")
			}
			label := "Пауза"
			if status.Paused {
				label = "Дальше"
			}
			button(428, 84, 0x554539, label)
			button(518, 78, 0x4535a3, "Стоп")
		})
	}
}
