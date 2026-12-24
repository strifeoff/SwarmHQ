package folderpick

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// No user input is interpolated into the command. The only output is the
// chosen folder, encoded as UTF-8 even under Windows PowerShell 5.
func PickFolder() (string, error) {
	exe := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	if !filepath.IsAbs(exe) {
		return "", ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	const script = `$ErrorActionPreference='Stop'
[Console]::OutputEncoding=[System.Text.UTF8Encoding]::new($false)
Add-Type -AssemblyName System.Windows.Forms
$picker=[System.Windows.Forms.FolderBrowserDialog]::new()
$picker.Description='Agentum'
try {
 if ($picker.ShowDialog() -eq [System.Windows.Forms.DialogResult]::OK) {
  [Console]::Write($picker.SelectedPath)
 }
} finally { $picker.Dispose() }`
	cmd := exec.CommandContext(ctx, exe, "-NoLogo", "-NoProfile", "-NonInteractive", "-STA", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.Output()
	if err != nil {
		return "", ErrUnsupported
	}
	return strings.TrimSpace(string(out)), nil
}
