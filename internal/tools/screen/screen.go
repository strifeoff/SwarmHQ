// Package screen provides the screen capability pack of Agentum: a
// screenshot tool that captures the display through the platform command,
// stores the capture as an artifact file, and asks a vision model about it.
// This is the last resort of the agent — programmatic control of the OS, the
// browser, or REAPER is always preferred; the screen is used only when no
// API exists. The capture never leaves the machine without passing the data
// policy: the model request that carries the image is a full policy check,
// and every capture waits for the user's confirmation.
package screen

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agentum/internal/agentlog"
	"agentum/internal/core"
)

// DefaultTimeout bounds one capture; MaxTimeout is the largest the tool
// arguments may ask for.
const (
	DefaultTimeout = 30 * time.Second
	MaxTimeout     = 5 * time.Minute
)

// Approve confirms a capture before it is taken, with the shape of the
// run_command confirmation. A nil Approve disables the tool.
type Approve func(description string) (bool, error)

// Config describes where the captures are stored and how they reach the
// model.
type Config struct {
	// ArtifactDir is where the capture files are written; empty uses a
	// temporary directory.
	ArtifactDir string
	// VisionModel names the model that answers about the capture; empty means
	// the tool only saves the artifact and reports the path.
	VisionModel string
	// Timeout bounds one capture when the tool arguments do not name one.
	Timeout time.Duration
}

// Options configures the journal, the confirmation, and the model request.
type Options struct {
	// Journal records the events of every operation; nil records nothing.
	Journal *agentlog.Journal
	// Slot names the journal slot the events are recorded under; empty uses
	// "screen".
	Slot string
	// Approve confirms every capture; nil disables the tool.
	Approve Approve
	// Ask sends one image to a vision model and returns its answer. The real
	// implementation is the provider of the run; tests inject a fake.
	Ask func(prompt, imageDataURL string) (string, error)
}

// Capture takes one screenshot and returns its PNG bytes. The real
// implementation runs the platform command; tests inject a fake.
type Capture func(ctx context.Context, timeout time.Duration) ([]byte, error)

// Tool is the screen tool of one pack.
type Tool struct {
	cfg  Config
	opts Options
	cap  Capture
}

// New returns the screen tool. The capture command is chosen for the platform
// it runs on; an unsupported platform answers with a clear tool error.
func New(cfg Config, opts Options) *Tool {
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	if opts.Slot == "" {
		opts.Slot = "screen"
	}
	return &Tool{cfg: cfg, opts: opts, cap: platformCapture}
}

// Tools returns the screen tools in registration order.
func (t *Tool) Tools() []core.Tool { return []core.Tool{t} }

// Name implements core.Tool.
func (*Tool) Name() string { return "screen_capture" }

// Description implements core.Tool.
func (*Tool) Description() string {
	return "Сделать снимок экрана (последний резерв: сначала используйте программный контроль — OS, браузер, REAPER). Только после подтверждения пользователем. Аргументы: prompt — вопрос модели о снимке (необязательно; если задан, снимок отправляется vision-модели); timeout_seconds — лимит времени (по умолчанию 30). Результат — путь к файлу-артефакту и ответ модели."
}

// Parameters implements core.Tool.
func (*Tool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"prompt":          map[string]any{"type": "string", "description": "вопрос vision-модели о снимке"},
			"timeout_seconds": map[string]any{"type": "integer", "description": "лимит времени в секундах (по умолчанию 30)"},
		},
	}
}

// Run captures the screen after the user's confirmation, saves the PNG as an
// artifact, and asks the vision model when a prompt is given.
func (t *Tool) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Prompt         string `json:"prompt"`
		TimeoutSeconds int    `json:"timeout_seconds"`
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	prompt := strings.TrimSpace(input.Prompt)
	if prompt != "" && t.opts.Ask == nil {
		return "", errors.New("vision-модель не настроена: снимок можно сохранить, но спросить о нём некого")
	}
	if t.opts.Approve == nil {
		t.op("screen_capture", "capture", "error")
		return "", errors.New("подтверждение пользователя недоступно: операция отклонена")
	}
	approved, err := t.opts.Approve("Сделать снимок экрана")
	if err != nil {
		t.op("screen_capture", "capture", "error")
		return "", fmt.Errorf("подтверждение: %w", err)
	}
	if !approved {
		t.op("screen_capture", "capture", "denied")
		return "пользователь не подтвердил снимок экрана", nil
	}
	timeout := t.cfg.Timeout
	if input.TimeoutSeconds > 0 {
		timeout = time.Duration(input.TimeoutSeconds) * time.Second
		if timeout > MaxTimeout {
			timeout = MaxTimeout
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	png, err := t.cap(runCtx, timeout)
	if err != nil {
		t.missing("screen_capture", err.Error())
		return "", fmt.Errorf("не удалось снять экран: %w", err)
	}
	path, err := t.writeArtifact(png)
	if err != nil {
		t.op("screen_capture", "capture", "error")
		return "", err
	}
	t.op("screen_capture", path, "done")
	out := fmt.Sprintf("снимок экрана сохранён (%d байт):\n%s%s", len(png), core.ArtifactMarker, path)
	if prompt == "" {
		return out, nil
	}
	// The image travels to the model as a data URL; the caller wires the
	// provider with the policy check of the run.
	answer, err := t.opts.Ask(prompt, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(png))
	if err != nil {
		t.op("screen_capture", prompt, "error")
		return "", fmt.Errorf("vision-модель: %w", err)
	}
	t.op("screen_capture", prompt, "done")
	return out + "\n\nОтвет модели:\n" + answer, nil
}

// writeArtifact saves the capture and returns its path.
func (t *Tool) writeArtifact(png []byte) (string, error) {
	dir := t.cfg.ArtifactDir
	if dir == "" {
		var err error
		dir, err = os.MkdirTemp("", "agentum-screen-")
		if err != nil {
			return "", fmt.Errorf("каталог артефактов: %w", err)
		}
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("каталог артефактов %s: %w", dir, err)
	}
	name := fmt.Sprintf("screen-%d.png", time.Now().UnixNano())
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, png, 0o600); err != nil {
		return "", fmt.Errorf("не удалось сохранить снимок: %w", err)
	}
	return path, nil
}

// op records one operation on the event journal.
func (t *Tool) op(tool, detail, state string) {
	if t.opts.Journal == nil {
		return
	}
	t.opts.Journal.Record(t.opts.Slot, agentlog.KindCapabilityOp, map[string]string{
		"pack": "screen", "tool": tool, "detail": clip(detail, 300), "state": state,
	})
}

// missing records an operation that could not run because the platform or a
// tool is absent.
func (t *Tool) missing(tool, what string) {
	if t.opts.Journal == nil {
		return
	}
	t.opts.Journal.Record(t.opts.Slot, agentlog.KindCapabilityMissing, map[string]string{
		"pack": "screen", "tool": tool, "missing": clip(what, 300),
	})
}

// clip trims text to n runes for the journal.
func clip(text string, n int) string {
	text = strings.TrimSpace(text)
	runes := []rune(text)
	if len(runes) <= n {
		return text
	}
	return string(runes[:n]) + "…"
}

// decode unmarshals tool arguments into v, reporting a readable error.
func decode(v any, args json.RawMessage) error {
	if err := json.Unmarshal(args, v); err != nil {
		return fmt.Errorf("не разобраны аргументы: %w", err)
	}
	return nil
}
