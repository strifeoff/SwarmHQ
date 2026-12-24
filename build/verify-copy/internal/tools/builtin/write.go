package builtin

import (
	"context"
	"encoding/json"
	"fmt"

	"agentum/internal/agentlog"
	"agentum/internal/core"
	"agentum/internal/workspace"
)

// DefaultWriteMaxBytes is the default size limit of write_file content.
const DefaultWriteMaxBytes int64 = 4 << 20

// writeFile creates or overwrites a workspace file.
type writeFile struct {
	ws       workspace.Workspace
	maxBytes int64
	journal  *agentlog.Journal
	slot     string
}

// NewWriteFile creates the write_file tool. A non-positive maxBytes falls
// back to DefaultWriteMaxBytes. A non-nil journal receives the diff of every
// change under the given slot label.
func NewWriteFile(ws workspace.Workspace, maxBytes int64, journal *agentlog.Journal, slot string) core.Tool {
	if maxBytes <= 0 {
		maxBytes = DefaultWriteMaxBytes
	}
	return &writeFile{ws: ws, maxBytes: maxBytes, journal: journal, slot: slot}
}

func (*writeFile) Name() string { return "write_file" }

func (*writeFile) Description() string {
	return "Создать или перезаписать текстовый файл рабочей области; родительские каталоги создаются автоматически. Аргументы: path — путь файла, content — полное содержимое."
}

func (*writeFile) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path":    map[string]any{"type": "string", "description": "путь файла внутри рабочей области"},
			"content": map[string]any{"type": "string", "description": "новое содержимое файла"},
		},
		"required": []string{"path", "content"},
	}
}

func (t *writeFile) Run(ctx context.Context, args json.RawMessage) (string, error) {
	if ctxDone(ctx) {
		return "", ctx.Err()
	}
	var input struct {
		Path    string  `json:"path"`
		Content *string `json:"content"`
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	if input.Path == "" {
		return "", fmt.Errorf("не передан аргумент path")
	}
	if input.Content == nil {
		return "", fmt.Errorf("не передан аргумент content")
	}
	content := *input.Content
	if int64(len(content)) > t.maxBytes {
		return "", fmt.Errorf("содержимое слишком большое: %d байт при лимите %d", len(content), t.maxBytes)
	}
	before := oldContent(t.ws, input.Path)
	if err := t.ws.WriteFile(input.Path, []byte(content)); err != nil {
		return "", fmt.Errorf("не удалось записать %s: %w", input.Path, err)
	}
	recordDiff(t.journal, t.slot, input.Path, before, []byte(content))
	return fmt.Sprintf("записано %d байт в %s", len(content), input.Path), nil
}
