package ospack

// This file implements open_url: the address is opened with the system handler
// through the platform mapping, behind a confirmation and a timeout. The tool
// is an internet tool: the data policy of a project checks it before it runs.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// openURL opens one address with the system handler.
type openURL struct {
	pack
}

func (*openURL) Name() string { return "open_url" }

func (*openURL) Description() string {
	return "Открыть адрес в браузере системы через системный обработчик (только после подтверждения пользователем). Аргументы: url — адрес со схемой http или https; timeout_seconds — лимит времени (по умолчанию 60)."
}

func (*openURL) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"url":             map[string]any{"type": "string", "description": "адрес со схемой http или https"},
			"timeout_seconds": map[string]any{"type": "integer", "description": "лимит времени в секундах (по умолчанию 60)"},
		},
		"required": []string{"url"},
	}
}

// Internet reports that the tool can reach the internet, so the data policy of
// a project checks it before it runs.
func (*openURL) Internet() bool { return true }

func (t *openURL) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		URL            string `json:"url"`
		TimeoutSeconds int    `json:"timeout_seconds"`
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	raw := strings.TrimSpace(input.URL)
	if err := validateURL(raw); err != nil {
		return "", err
	}
	approved, err := t.confirm(fmt.Sprintf("Открыть в браузере: %s", clip(raw, 300)))
	if err != nil {
		t.op("open_url", raw, "error")
		return "", fmt.Errorf("подтверждение: %w", err)
	}
	if !approved {
		t.op("open_url", raw, "denied")
		return fmt.Sprintf("пользователь не подтвердил открытие адреса: %s", raw), nil
	}
	name, cmdArgs, ok := openURLArgs(raw)
	if !ok {
		t.missing("open_url", "системный обработчик ссылок недоступен на этой платформе")
		return "", errors.New("открытие ссылок недоступно на этой платформе")
	}
	if _, err := t.opts.LookPath(name); err != nil {
		t.missing("open_url", name+" не найден в системе")
		return "", fmt.Errorf("системный обработчик ссылок (%s) не найден: %w", name, err)
	}
	out, err := t.opts.Exec.Run(ctx, name, cmdArgs, t.timeoutFor(input.TimeoutSeconds))
	if err != nil {
		t.op("open_url", raw, "error")
		return "", fmt.Errorf("не удалось открыть адрес: %w", err)
	}
	t.op("open_url", raw, "done")
	_ = out
	return fmt.Sprintf("адрес открыт в системном браузере: %s", raw), nil
}

// validateURL accepts only the web schemes: an agent must never be talked into
// opening a file:// or javascript:// address through the system handler.
func validateURL(raw string) error {
	if raw == "" {
		return errors.New("не передан аргумент url")
	}
	if len(raw) > 2048 {
		return errors.New("слишком длинный адрес")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("адрес не разобран: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("поддерживаются только схемы http и https, получена %q", u.Scheme)
	}
	if u.User != nil {
		return errors.New("адрес не должен содержать учётные данные")
	}
	if u.Hostname() == "" {
		return errors.New("в адресе нет хоста")
	}
	return nil
}
