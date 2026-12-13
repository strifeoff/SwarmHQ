//go:build windows

package notify

// The Windows mapping: notifications through a PowerShell tray toast, the
// sound through the console beep. The texts travel base64-encoded, so no
// quoting can break the script.

import (
	"encoding/base64"
	"fmt"
)

// notifyArgs maps a notification to a PowerShell script that shows a tray
// toast and keeps the icon alive for the seconds it takes.
func notifyArgs(title, body string) (string, []string, bool) {
	script := fmt.Sprintf(`$t=[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('%s'));`+
		`$b=[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('%s'));`+notifyPowerShellBody,
		base64.StdEncoding.EncodeToString([]byte(title)),
		base64.StdEncoding.EncodeToString([]byte(body)))
	return "powershell", []string{"-NoProfile", "-NonInteractive", "-Command", script}, true
}

// notifyPowerShellBody is the toast code; it reads the decoded texts from the
// variables the caller prepends.
const notifyPowerShellBody = `
Add-Type -AssemblyName System.Windows.Forms;
Add-Type -AssemblyName System.Drawing;
$n=New-Object System.Windows.Forms.NotifyIcon;
$n.Icon=[System.Drawing.SystemIcons]::Information;
$n.Visible=$true;
$n.ShowBalloonTip(5000,$t,$b,[System.Windows.Forms.ToolTipIcon]::Info);
Start-Sleep -Seconds 6;
$n.Dispose();`

// soundArgs maps the sound of one event to a console beep of its own: success
// is high and short, failure low and long, and the rest sit in between, so
// every notification sounds distinct without any audio file.
func soundArgs(event string) (string, []string, bool) {
	pair, ok := windowsBeeps[event]
	if !ok {
		pair = [2]int{880, 400}
	}
	script := fmt.Sprintf("[console]::beep(%d,%d)", pair[0], pair[1])
	return "powershell", []string{"-NoProfile", "-NonInteractive", "-Command", script}, true
}

// windowsBeeps is the per-event beep map: frequency in hertz and duration in
// milliseconds.
var windowsBeeps = map[string][2]int{
	EventTaskDone:  {880, 300},
	EventTaskFail:  {220, 600},
	EventQuestion:  {660, 400},
	EventBudget:    {440, 500},
	EventPolicy:    {330, 500},
	EventCancelled: {550, 250},
}
