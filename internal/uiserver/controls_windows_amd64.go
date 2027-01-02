package uiserver

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

func (windowsScreen) foreground() windowID {
	defer pixels()()
	h := win("GetForegroundWindow")
	v := windowID{Handle: h, Thread: win("GetWindowThreadProcessId", h, 0)}
	if h == 0 || v.Thread == 0 || win("GetWindowRect", h, uintptr(unsafe.Pointer(&v.Rect))) == 0 {
		return windowID{}
	}
	return v
}

// Only the foreground window, no editable fields or value patterns.
const inspectControls = `
$ErrorActionPreference='Stop'
Add-Type -AssemblyName UIAutomationClient
Add-Type -AssemblyName UIAutomationTypes
[Console]::OutputEncoding=[Text.UTF8Encoding]::new($false)
$root=[Windows.Automation.AutomationElement]::FromHandle([IntPtr]([long]$env:AGENTUM_UI_HWND))
$els=$root.FindAll([Windows.Automation.TreeScope]::Descendants,[Windows.Automation.Condition]::TrueCondition)
$seen=0
$list=@(foreach($a in $els){
 try{
 $c=$a.Current
 if($c.IsPassword -or !$c.IsEnabled -or $c.IsOffscreen){continue}
 $kind=$c.ControlType.ProgrammaticName.Split('.')[-1]
 if($kind -eq 'Pane' -and $c.ClassName -eq 'Button'){$kind='Button'}
 if($kind -notin 'Button','CheckBox','RadioButton','MenuItem','ComboBox','TabItem','Hyperlink','ListItem'){continue}
 $b=$c.BoundingRectangle
 if($b.Width -lt 3 -or $b.Height -lt 3 -or !$c.Name -or $c.Name.Length -gt 72){continue}
 if($c.Name -match '[\p{C}]|(?i)bearer |sk-|ghp_|token=|password='){continue}
 [pscustomobject]@{Name=$c.Name;Kind=$kind;X=[int]($b.Left+$b.Width/2);Y=[int]($b.Top+$b.Height/2)}
 $seen++
 if($seen -ge 40){break}
 }catch{}
})
ConvertTo-Json -Compress -InputObject $list
`

func (windowsScreen) controls(ctx context.Context, w windowID, s display) []uiControl {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	exe := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.CommandContext(ctx, exe, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", inspectControls)
	cmd.Dir = filepath.Dir(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Env = append(os.Environ(), "AGENTUM_UI_HWND="+strconv.FormatUint(uint64(w.Handle), 10))
	raw, err := cmd.Output()
	var items []uiControl
	if err != nil || len(raw) > 65536 || json.Unmarshal(raw, &items) != nil || len(items) > 40 {
		return nil
	}
	visible := items[:0]
	for _, v := range items {
		if v.X < s.left || v.Y < s.top || v.X >= s.left+s.w || v.Y >= s.top+s.h || v.X < int(w.Rect[0]) || v.Y < int(w.Rect[1]) || v.X >= int(w.Rect[2]) || v.Y >= int(w.Rect[3]) {
			continue
		}
		v.X = (v.X - s.left) * s.width / s.w
		v.Y = (v.Y - s.top) * s.height / s.h
		visible = append(visible, v)
	}
	return visible
}
