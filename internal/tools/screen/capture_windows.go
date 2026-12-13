//go:build windows

package screen

// This file captures the screen on Windows through PowerShell: the capture
// travels as base64 text so no quoting can break it.

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// capturePowerShell is the script that grabs the primary screen and prints
// the PNG as base64 on one line.
const capturePowerShell = `
Add-Type -AssemblyName System.Windows.Forms;
Add-Type -AssemblyName System.Drawing;
$b=[System.Windows.Forms.SystemInformation]::VirtualScreen;
$bmp=New-Object System.Drawing.Bitmap($b.Width,$b.Height);
$g=[System.Drawing.Graphics]::FromImage($bmp);
$g.CopyFromScreen($b.Left,$b.Top,0,0,$bmp.Size);
$ms=New-Object System.IO.MemoryStream;
$bmp.Save($ms,[System.Drawing.Imaging.ImageFormat]::Png);
$g.Dispose();$bmp.Dispose();
[Console]::OutputEncoding=[Text.Encoding]::UTF8;
[Convert]::ToBase64String($ms.ToArray());
$ms.Dispose();`

// platformCapture grabs the primary screen through PowerShell.
func platformCapture(ctx context.Context, timeout time.Duration) ([]byte, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "powershell", "-NoProfile", "-NonInteractive", "-Command", capturePowerShell)
	out, err := cmd.Output()
	if runCtx.Err() != nil {
		return nil, fmt.Errorf("снимок экрана не завершился за %s", timeout)
	}
	if err != nil {
		return nil, fmt.Errorf("powershell screencopy: %w", err)
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(out)))
	if err != nil {
		return nil, fmt.Errorf("ответ PowerShell не разобран: %w", err)
	}
	if len(data) == 0 {
		return nil, errors.New("PowerShell вернул пустой снимок")
	}
	return data, nil
}
