package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"agentum/internal/agentlog"
	"agentum/internal/core"
	"agentum/internal/workspace"
)

// editFile replaces an exact fragment of a workspace file: the surgical edit
// the file tools otherwise lack, so a model changes three lines without
// rewriting the whole file.
type editFile struct {
	ws       workspace.Workspace
	maxBytes int64
	journal  *agentlog.Journal
	slot     string
}

// NewEditFile creates the edit_file tool. A non-positive maxBytes falls back
// to DefaultWriteMaxBytes. A non-nil journal receives the diff of every
// change under the given slot label.
func NewEditFile(ws workspace.Workspace, maxBytes int64, journal *agentlog.Journal, slot string) core.Tool {
	if maxBytes <= 0 {
		maxBytes = DefaultWriteMaxBytes
	}
	return &editFile{ws: ws, maxBytes: maxBytes, journal: journal, slot: slot}
}

func (*editFile) Name() string { return "edit_file" }

func (*editFile) Description() string {
	return "Точечно изменить текстовый файл: заменить точный фрагмент old_text на new_text. Фрагмент должен встречаться в файле ровно один раз, иначе ошибка (или укажите replace_all). Перечитайте файл через read_file и скопируйте фрагмент точно, включая отступы и переносы строк. Аргументы: path — путь файла; old_text — фрагмент для замены; new_text — новая замена (пустая строка удаляет фрагмент); replace_all — заменять все совпадения (по умолчанию нет)."
}

func (*editFile) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path":        map[string]any{"type": "string", "description": "путь файла внутри рабочей области"},
			"old_text":    map[string]any{"type": "string", "description": "точный фрагмент файла для замены"},
			"new_text":    map[string]any{"type": "string", "description": "новая замена фрагмента"},
			"replace_all": map[string]any{"type": "boolean", "description": "заменять все совпадения, а не требовать единственного (по умолчанию нет)"},
		},
		"required": []string{"path", "old_text"},
	}
}

func (t *editFile) Run(ctx context.Context, args json.RawMessage) (string, error) {
	if ctxDone(ctx) {
		return "", ctx.Err()
	}
	var input struct {
		Path       string  `json:"path"`
		OldText    *string `json:"old_text"`
		NewText    *string `json:"new_text"`
		ReplaceAll bool    `json:"replace_all"`
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	if input.Path == "" {
		return "", fmt.Errorf("не передан аргумент path")
	}
	if input.OldText == nil {
		return "", fmt.Errorf("не передан аргумент old_text")
	}
	oldText := *input.OldText
	if oldText == "" {
		return "", fmt.Errorf("old_text пуст: укажите фрагмент, который нужно заменить")
	}
	newText := ""
	if input.NewText != nil {
		newText = *input.NewText
	}
	entry, err := t.ws.Stat(input.Path)
	if err != nil {
		return "", fmt.Errorf("не удалось открыть %s: %w", input.Path, err)
	}
	if entry.Dir {
		return "", fmt.Errorf("%s — каталог, укажите файл", input.Path)
	}
	data, err := t.ws.ReadFile(input.Path)
	if err != nil {
		return "", fmt.Errorf("не удалось прочитать %s: %w", input.Path, err)
	}
	text := string(data)
	count := strings.Count(text, oldText)
	switch {
	case count == 0:
		return "", fmt.Errorf("в файле %s нет ни одного совпадения с old_text: перечитайте файл и скопируйте фрагмент точно", input.Path)
	case count > 1 && !input.ReplaceAll:
		return "", fmt.Errorf("old_text встречается в %s %d раз: добавьте контекста, чтобы фрагмент стал единственным, или укажите replace_all: true", input.Path, count)
	}
	if int64(len(newText)) > t.maxBytes {
		return "", fmt.Errorf("новая замена слишком большая: %d байт при лимите %d", len(newText), t.maxBytes)
	}
	updated := strings.ReplaceAll(text, oldText, newText)
	if err := t.ws.WriteFile(input.Path, []byte(updated)); err != nil {
		return "", fmt.Errorf("не удалось записать %s: %w", input.Path, err)
	}
	recordDiff(t.journal, t.slot, input.Path, []byte(text), []byte(updated))
	return fmt.Sprintf("обновлено %s: заменено фрагментов: %d", input.Path, count), nil
}
