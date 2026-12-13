//go:build darwin

package ospack

// The exact macOS command mappings, checked on a macOS host.

import (
	"strings"
	"testing"
)

func TestDarwinOpenURLArgs(t *testing.T) {
	name, args, ok := openURLArgs("https://example.com/a?b=1")
	if !ok || name != "open" || len(args) != 1 || args[0] != "https://example.com/a?b=1" {
		t.Errorf("openURLArgs = %q %v %v", name, args, ok)
	}
}

func TestDarwinScriptArgs(t *testing.T) {
	name, args, ok := scriptArgs("applescript", `tell application "Finder" to activate`)
	if !ok || name != "osascript" || len(args) != 2 || args[0] != "-e" || args[1] != `tell application "Finder" to activate` {
		t.Errorf("scriptArgs = %q %v %v", name, args, ok)
	}
	if _, _, ok := scriptArgs("powershell", "x"); ok {
		t.Error("powershell must be unavailable on macOS")
	}
	if _, _, ok := scriptArgs("shell", "x"); ok {
		t.Error("shell scripts must be unavailable on macOS")
	}
}

func TestDarwinNotifyArgs(t *testing.T) {
	name, args, ok := notifyArgs("Готово", `строка "в кавычках" и \`)
	if !ok || name != "osascript" || len(args) != 2 || args[0] != "-e" {
		t.Fatalf("notifyArgs = %q %v %v", name, args, ok)
	}
	script := args[1]
	if !strings.HasPrefix(script, "display notification ") || !strings.Contains(script, `with title "Готово"`) {
		t.Errorf("notify script = %q", script)
	}
	if !strings.Contains(script, `\"в кавычках\"`) || !strings.Contains(script, `\\`) {
		t.Errorf("notify script does not escape the texts: %q", script)
	}
}

func TestDarwinAppleScriptStringFlattens(t *testing.T) {
	got := appleScriptString("первая\nвторая\rтретья")
	if strings.ContainsAny(got, "\n\r") {
		t.Errorf("appleScriptString kept a newline: %q", got)
	}
}
