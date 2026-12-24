//go:build browser_integration

package browser

// Integration test against a real Chrome or Chromium. It runs only with the
// browser_integration build tag, because it starts a real browser process and
// needs the internet:
//
//	go test -tags browser_integration ./internal/tools/browser/
//
// The test needs a browser binary on the system; with no browser installed it
// skips instead of failing.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestIntegrationNavigateAndText(t *testing.T) {
	path, err := findChrome()
	if err != nil {
		t.Skipf("no browser installed: %v", err)
	}
	b := New(Config{ChromePath: path, Timeout: 60 * time.Second}, Options{})
	defer b.Close()
	args, _ := json.Marshal(map[string]any{"url": "https://example.com"})
	out, err := toolRun(b, "browser_navigate", args)
	if err != nil {
		t.Fatalf("browser_navigate: %v", err)
	}
	if !strings.Contains(out, "example.com") {
		t.Errorf("navigate output = %q", out)
	}
	text, err := toolRun(b, "browser_extract_text", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("browser_extract_text: %v", err)
	}
	if !strings.Contains(strings.ToLower(text), "example") {
		t.Errorf("page text = %q", text)
	}
}

func toolRun(b *Browser, name string, args json.RawMessage) (string, error) {
	for _, tool := range b.Tools() {
		if tool.Name() == name {
			return tool.Run(context.Background(), args)
		}
	}
	return "", nil
}
