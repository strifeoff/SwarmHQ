package screen

// Tests for the screen pack. The capture is injected, so no real screenshot
// is taken; the vision request is a fake that records what it was asked.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"agentum/internal/agentlog"
	"agentum/internal/core"
)

func yes(string) (bool, error) { return true, nil }

func no(string) (bool, error) { return false, nil }

func newTool(t *testing.T, png []byte, ask func(string, string) (string, error), approve Approve) (*Tool, *agentlog.Journal) {
	t.Helper()
	journal := agentlog.NewJournal(0)
	tool := New(Config{ArtifactDir: t.TempDir()}, Options{Journal: journal, Approve: approve, Ask: ask})
	tool.cap = func(context.Context, time.Duration) ([]byte, error) { return png, nil }
	return tool, journal
}

func runTool(t *testing.T, tool core.Tool, args string) (string, error) {
	t.Helper()
	return tool.Run(context.Background(), json.RawMessage(args))
}

func findEvent(events []agentlog.Event, kind string, pairs ...string) bool {
	for _, ev := range events {
		if ev.Kind != kind {
			continue
		}
		ok := true
		for i := 0; i+1 < len(pairs); i += 2 {
			if ev.Payload[pairs[i]] != pairs[i+1] {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func TestToolContract(t *testing.T) {
	tool, _ := newTool(t, []byte("png"), nil, yes)
	var asTool core.Tool = tool
	if asTool.Name() != "screen_capture" {
		t.Errorf("Name = %q", asTool.Name())
	}
	if asTool.Description() == "" {
		t.Error("no description")
	}
	params := asTool.Parameters()
	if params["type"] != "object" {
		t.Errorf("Parameters = %+v", params)
	}
	// The screen is not an internet tool by itself: the data policy of the
	// run checks the vision request, not the capture.
	if it, ok := asTool.(core.InternetTooler); ok && it.Internet() {
		t.Error("screen_capture must not claim internet access")
	}
}

func TestCaptureArtifact(t *testing.T) {
	png := []byte("\x89PNG fake")
	tool, journal := newTool(t, png, nil, yes)
	out, err := runTool(t, tool, `{}`)
	if err != nil {
		t.Fatal(err)
	}
	paths := core.ExtractArtifacts(out)
	if len(paths) != 1 {
		t.Fatalf("artifacts = %v, output = %q", paths, out)
	}
	data, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(png) {
		t.Errorf("artifact content = %q", data)
	}
	if !findEvent(journal.Snapshot(), agentlog.KindCapabilityOp, "tool", "screen_capture", "state", "done") {
		t.Error("the journal misses the capture event")
	}
}

func TestCaptureConfirmations(t *testing.T) {
	png := []byte("png")
	// Refused: nothing is captured.
	captured := false
	tool, journal := newTool(t, png, nil, no)
	tool.cap = func(context.Context, time.Duration) ([]byte, error) {
		captured = true
		return png, nil
	}
	out, err := runTool(t, tool, `{}`)
	if err != nil || !strings.Contains(out, "не подтвердил") {
		t.Errorf("refused = %q, %v", out, err)
	}
	if captured {
		t.Error("a refused capture was taken")
	}
	if !findEvent(journal.Snapshot(), agentlog.KindCapabilityOp, "tool", "screen_capture", "state", "denied") {
		t.Error("the journal misses the denial")
	}
	// No confirmer: the tool refuses instead of capturing.
	tool2, _ := newTool(t, png, nil, nil)
	if _, err := runTool(t, tool2, `{}`); err == nil {
		t.Error("a capture ran without a confirmer")
	}
}

func TestCaptureMissing(t *testing.T) {
	journal := agentlog.NewJournal(0)
	tool := New(Config{ArtifactDir: t.TempDir()}, Options{Journal: journal, Approve: yes})
	tool.cap = func(context.Context, time.Duration) ([]byte, error) {
		return nil, errors.New("screencapture: нет прав")
	}
	_, err := runTool(t, tool, `{}`)
	if err == nil || !strings.Contains(err.Error(), "не удалось снять экран") {
		t.Errorf("capture error = %v", err)
	}
	if !findEvent(journal.Snapshot(), agentlog.KindCapabilityMissing, "tool", "screen_capture") {
		t.Error("the journal misses the missing event")
	}
}

func TestVisionRequest(t *testing.T) {
	png := []byte("\x89PNG fake")
	var gotPrompt, gotImage string
	tool, journal := newTool(t, png, func(prompt, image string) (string, error) {
		gotPrompt, gotImage = prompt, image
		return "на экране открыт терминал", nil
	}, yes)
	out, err := runTool(t, tool, `{"prompt":"что на экране?"}`)
	if err != nil {
		t.Fatal(err)
	}
	if gotPrompt != "что на экране?" {
		t.Errorf("prompt = %q", gotPrompt)
	}
	if !strings.HasPrefix(gotImage, "data:image/png;base64,") {
		t.Error("the image is not a data URL")
	}
	if !strings.Contains(out, "на экране открыт терминал") {
		t.Errorf("output = %q", out)
	}
	if !findEvent(journal.Snapshot(), agentlog.KindCapabilityOp, "tool", "screen_capture", "state", "done") {
		t.Error("the journal misses the vision event")
	}
}

func TestVisionNotConfigured(t *testing.T) {
	tool, _ := newTool(t, []byte("png"), nil, yes)
	if _, err := runTool(t, tool, `{"prompt":"что на экране?"}`); err == nil {
		t.Error("a vision request ran without a model")
	}
}

func TestVisionError(t *testing.T) {
	tool, journal := newTool(t, []byte("png"), func(string, string) (string, error) {
		return "", errors.New("модель недоступна")
	}, yes)
	_, err := runTool(t, tool, `{"prompt":"что?"}`)
	if err == nil || !strings.Contains(err.Error(), "модель недоступна") {
		t.Errorf("vision error = %v", err)
	}
	if !findEvent(journal.Snapshot(), agentlog.KindCapabilityOp, "tool", "screen_capture", "state", "error") {
		t.Error("the journal misses the vision error")
	}
}

func TestTimeoutCap(t *testing.T) {
	tool, _ := newTool(t, []byte("png"), nil, yes)
	var got time.Duration
	tool.cap = func(_ context.Context, timeout time.Duration) ([]byte, error) {
		got = timeout
		return []byte("png"), nil
	}
	if _, err := runTool(t, tool, `{"timeout_seconds":999999}`); err != nil {
		t.Fatal(err)
	}
	if got != MaxTimeout {
		t.Errorf("timeout = %s, want the %s cap", got, MaxTimeout)
	}
}

func TestClip(t *testing.T) {
	if got := clip("  короткое  ", 10); got != "короткое" {
		t.Errorf("clip = %q", got)
	}
	long := strings.Repeat("д", 50)
	if got := clip(long, 10); len([]rune(got)) != 11 {
		t.Errorf("clip length = %d runes", len([]rune(got)))
	}
}
