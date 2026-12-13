package ospack

// This file implements notify: a system notification per platform, behind a
// confirmation and a timeout.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// notify raises one system notification.
type notify struct {
	pack
}

func (*notify) Name() string { return "notify" }

func (*notify) Description() string {
	return "Показать системное уведомление после подтверждения пользователем. Аргументы: body — текст уведомления; title — заголовок (по умолчанию Agentum); timeout_seconds — лимит времени (по умолчанию 60)."
}

func (*notify) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"body":            map[string]any{"type": "string", "description": "текст уведомления"},
			"title":           map[string]any{"type": "string", "description": "заголовок (по умолчанию Agentum)"},
			"timeout_seconds": map[string]any{"type": "integer", "description": "лимит времени в секундах (по умолчанию 60)"},
		},
		"required": []string{"body"},
	}
}

func (t *notify) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Body           string `json:"body"`
		Title          string `json:"title"`
		TimeoutSeconds int    `json:"timeout_seconds"`
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	body := strings.TrimSpace(input.Body)
	if body == "" {
		return "", errors.New("не передан аргумент body")
	}
	title := strings.TrimSpace(input.Title)
	if title == "" {
		title = "Agentum"
	}
	if !hasNotify {
		t.missing("notify", "системные уведомления недоступны на этой платформе")
		return "", errors.New("системные уведомления недоступны на этой платформе")
	}
	approved, err := t.confirm(fmt.Sprintf("Показать уведомление «%s»: %s", clip(title, 100), clip(body, 300)))
	if err != nil {
		t.op("notify", title+": "+body, "error")
		return "", fmt.Errorf("подтверждение: %w", err)
	}
	if !approved {
		t.op("notify", title+": "+body, "denied")
		return "пользователь не подтвердил показ уведомления", nil
	}
	name, cmdArgs, ok := notifyArgs(title, body)
	if !ok {
		t.missing("notify", "системные уведомления недоступны на этой платформе")
		return "", errors.New("системные уведомления недоступны на этой платформе")
	}
	if _, err := t.opts.LookPath(name); err != nil {
		t.missing("notify", name+" не найден в системе")
		return "", fmt.Errorf("средство уведомлений (%s) не найдено: %w", name, err)
	}
	if _, err := t.opts.Exec.Run(ctx, name, cmdArgs, t.timeoutFor(input.TimeoutSeconds)); err != nil {
		t.op("notify", title+": "+body, "error")
		return "", fmt.Errorf("не удалось показать уведомление: %w", err)
	}
	t.op("notify", title+": "+body, "done")
	return "уведомление показано", nil
}
