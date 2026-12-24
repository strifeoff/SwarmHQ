//go:build windows

package ospack

// This file maps the operations of the pack to the Windows commands: the shell
// handler "rundll32 url.dll,FileProtocolHandler", the PowerShell runner, and
// notifications through a PowerShell balloon tip. The texts of a notification
// travel base64-encoded, so no quoting can break the script.

import (
	"encoding/base64"
	"fmt"
)

// Platform support: Windows carries PowerShell and notifications.
const (
	hasApplescript = false
	hasPowerShell  = true
	hasShellScript = false
	hasNotify      = true
)

// openURLArgs returns the Windows command that opens an address with the
// system handler. The address is validated by the tool before this is called.
func openURLArgs(raw string) (string, []string, bool) {
	return "rundll32", []string{"url.dll,FileProtocolHandler", raw}, true
}

// scriptArgs maps a script to the PowerShell invocation. The script travels as
// one argument, so no shell ever interprets it.
func scriptArgs(kind, script string) (string, []string, bool) {
	if kind != "powershell" {
		return "", nil, false
	}
	return "powershell", []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script}, true
}

// notifyArgs maps a notification to a PowerShell script that shows a balloon
// tip and keeps the icon alive for the seconds it takes.
func notifyArgs(title, body string) (string, []string, bool) {
	script := fmt.Sprintf(`$t=[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('%s'));`+
		`$b=[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('%s'));`+notifyPowerShellBody,
		base64.StdEncoding.EncodeToString([]byte(title)),
		base64.StdEncoding.EncodeToString([]byte(body)))
	return "powershell", []string{"-NoProfile", "-NonInteractive", "-Command", script}, true
}

// notifyPowerShellBody is the balloon-tip code; it reads the decoded texts from
// the variables the caller prepends.
const notifyPowerShellBody = `
Add-Type -AssemblyName System.Windows.Forms;
Add-Type -AssemblyName System.Drawing;
$n=New-Object System.Windows.Forms.NotifyIcon;
$n.Icon=[System.Drawing.SystemIcons]::Information;
$n.Visible=$true;
$n.ShowBalloonTip(5000,$t,$b,[System.Windows.Forms.ToolTipIcon]::Info);
Start-Sleep -Seconds 6;
$n.Dispose();`
