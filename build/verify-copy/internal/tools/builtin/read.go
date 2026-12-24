package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"agentum/internal/core"
	"agentum/internal/workspace"
)

// DefaultReadMaxBytes is the default size limit of read_file: a file above
// the limit is only readable with an explicit line range.
const DefaultReadMaxBytes int64 = 1 << 20

// readFile returns the content of a workspace file, optionally limited to a
// range of lines.
type readFile struct {
	ws       workspace.Workspace
	maxBytes int64
}

// NewReadFile creates the read_file tool. A non-positive maxBytes falls back
// to DefaultReadMaxBytes.
func NewReadFile(ws workspace.Workspace, maxBytes int64) core.Tool {
	if maxBytes <= 0 {
		maxBytes = DefaultReadMaxBytes
	}
	return &readFile{ws: ws, maxBytes: maxBytes}
}

func (*readFile) Name() string { return "read_file" }

func (*readFile) Description() string {
	return "Прочитать текстовый файл рабочей области. Аргументы: path — путь файла; start_line и end_line — диапазон строк включительно, нумерация с 1 (необязательно). Без диапазона большие файлы не читаются."
}

func (*readFile) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path":       map[string]any{"type": "string", "description": "путь файла внутри рабочей области"},
			"start_line": map[string]any{"type": "integer", "description": "первая строка диапазона, с 1 (необязательно)"},
			"end_line":   map[string]any{"type": "integer", "description": "последняя строка диапазона включительно (необязательно)"},
		},
		"required": []string{"path"},
	}
}

func (t *readFile) Run(ctx context.Context, args json.RawMessage) (string, error) {
	if ctxDone(ctx) {
		return "", ctx.Err()
	}
	var input struct {
		Path      string `json:"path"`
		StartLine int    `json:"start_line"`
		EndLine   int    `json:"end_line"`
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	if input.Path == "" {
		return "", fmt.Errorf("не передан аргумент path")
	}
	if input.StartLine < 0 || input.EndLine < 0 {
		return "", fmt.Errorf("номера строк должны быть неотрицательными")
	}
	if input.StartLine > 0 && input.EndLine > 0 && input.EndLine < input.StartLine {
		return "", fmt.Errorf("end_line (%d) меньше start_line (%d)", input.EndLine, input.StartLine)
	}
	entry, err := t.ws.Stat(input.Path)
	if err != nil {
		return "", fmt.Errorf("не удалось открыть %s: %w", input.Path, err)
	}
	if entry.Dir {
		return "", fmt.Errorf("%s — каталог, укажите файл; список файлов даёт list_dir", input.Path)
	}
	hasRange := input.StartLine > 0 || input.EndLine > 0
	if !hasRange && entry.Size > t.maxBytes {
		return "", fmt.Errorf("файл слишком большой: %d байт при лимите %d; укажите start_line и end_line", entry.Size, t.maxBytes)
	}
	data, err := t.ws.ReadFile(input.Path)
	if err != nil {
		return "", fmt.Errorf("не удалось прочитать %s: %w", input.Path, err)
	}
	text := string(data)
	if hasRange {
		text, err = lineRange(text, input.StartLine, input.EndLine)
		if err != nil {
			return "", fmt.Errorf("%s: %w", input.Path, err)
		}
	}
	if int64(len(text)) > t.maxBytes {
		cut := int(t.maxBytes)
		if i := strings.LastIndexByte(text[:cut], '\n'); i > 0 {
			cut = i + 1
		}
		text = text[:cut] + fmt.Sprintf("… (показана не вся часть: превышен лимит %d байт)\n", t.maxBytes)
	}
	return text, nil
}

// lineRange extracts lines [start, end] from text, numbered from 1. A zero
// start means the first line and a zero end means the last line.
func lineRange(text string, start, end int) (string, error) {
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1] // A trailing newline is not an empty line.
	}
	if start <= 0 {
		start = 1
	}
	if start > len(lines) {
		return "", fmt.Errorf("диапазон вне файла: в файле %d строк, запрошена строка %d", len(lines), start)
	}
	if end <= 0 || end > len(lines) {
		end = len(lines)
	}
	return strings.Join(lines[start-1:end], "\n") + "\n", nil
}
