package browser

// This file implements the five browser tools. All of them are internet
// tools: the data policy of a project checks them before they run. Click and
// evaluate additionally wait for the user's confirmation.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"agentum/internal/core"
)

// toolBase carries the browser and the shared argument decoding.
type toolBase struct{ b *Browser }

// timeoutArg is the optional per-call timeout every tool accepts.
type timeoutArg struct {
	TimeoutSeconds int `json:"timeout_seconds"`
}

func decode(v any, args json.RawMessage) error {
	if err := json.Unmarshal(args, v); err != nil {
		return fmt.Errorf("не разобраны аргументы: %w", err)
	}
	return nil
}

// validateURL accepts only the web schemes: the browser must never be talked
// into opening a file:// or javascript:// address.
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
	if u.Hostname() == "" {
		return errors.New("в адресе нет хоста")
	}
	return nil
}

// navigateTool opens one page.
type navigateTool struct{ toolBase }

func (navigateTool) Name() string { return "browser_navigate" }

func (navigateTool) Description() string {
	return "Открыть страницу в браузере Agentum (отдельный профиль, без куки и настроек пользователя). Аргументы: url — адрес со схемой http или https; timeout_seconds — лимит времени (по умолчанию 30)."
}

func (navigateTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"url":             map[string]any{"type": "string", "description": "адрес со схемой http или https"},
			"timeout_seconds": map[string]any{"type": "integer", "description": "лимит времени в секундах (по умолчанию 30)"},
		},
		"required": []string{"url"},
	}
}

func (navigateTool) Internet() bool { return true }

func (t navigateTool) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		URL string `json:"url"`
		timeoutArg
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	raw := strings.TrimSpace(input.URL)
	if err := validateURL(raw); err != nil {
		return "", err
	}
	driver, err := t.b.driverFor()
	if err != nil {
		t.b.op("browser_navigate", raw, "error")
		return "", err
	}
	runCtx, cancel := context.WithTimeout(ctx, t.b.timeoutFor(input.TimeoutSeconds))
	defer cancel()
	if err := driver.Navigate(runCtx, raw); err != nil {
		t.b.op("browser_navigate", raw, "error")
		return "", fmt.Errorf("не удалось открыть страницу: %w", err)
	}
	t.b.op("browser_navigate", raw, "done")
	return fmt.Sprintf("страница открыта: %s", raw), nil
}

// screenshotTool captures the page into an artifact file.
type screenshotTool struct{ toolBase }

var safeName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

func (screenshotTool) Name() string { return "browser_screenshot" }

func (screenshotTool) Description() string {
	return "Снять скриншот текущей страницы; файл сохраняется как артефакт, в ответе возвращается его путь. Аргументы: name — необязательное имя файла (латиница, цифры, точка, дефис); timeout_seconds — лимит времени (по умолчанию 30)."
}

func (screenshotTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"name":            map[string]any{"type": "string", "description": "необязательное имя файла скриншота"},
			"timeout_seconds": map[string]any{"type": "integer", "description": "лимит времени в секундах (по умолчанию 30)"},
		},
	}
}

func (screenshotTool) Internet() bool { return true }

func (t screenshotTool) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Name string `json:"name"`
		timeoutArg
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		name = fmt.Sprintf("browser-%d.png", time.Now().UnixNano())
	} else if !safeName.MatchString(name) {
		return "", errors.New("имя файла может содержать только латиницу, цифры, точку, дефис и подчёркивание")
	}
	if !strings.HasSuffix(strings.ToLower(name), ".png") {
		name += ".png"
	}
	driver, err := t.b.driverFor()
	if err != nil {
		t.b.op("browser_screenshot", name, "error")
		return "", err
	}
	runCtx, cancel := context.WithTimeout(ctx, t.b.timeoutFor(input.TimeoutSeconds))
	defer cancel()
	png, err := driver.Screenshot(runCtx)
	if err != nil {
		t.b.op("browser_screenshot", name, "error")
		return "", fmt.Errorf("не удалось снять скриншот: %w", err)
	}
	path, err := t.b.writeArtifact(name, png)
	if err != nil {
		t.b.op("browser_screenshot", name, "error")
		return "", err
	}
	t.b.op("browser_screenshot", name, "done")
	return fmt.Sprintf("скриншот сохранён (%d байт):\n%s%s", len(png), core.ArtifactMarker, path), nil
}

// extractTextTool reads the visible text of the page.
type extractTextTool struct{ toolBase }

func (extractTextTool) Name() string { return "browser_extract_text" }

func (extractTextTool) Description() string {
	return "Прочитать видимый текст текущей страницы (обрезается до 20000 символов). Аргументы: timeout_seconds — лимит времени (по умолчанию 30)."
}

func (extractTextTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"timeout_seconds": map[string]any{"type": "integer", "description": "лимит времени в секундах (по умолчанию 30)"},
		},
	}
}

func (extractTextTool) Internet() bool { return true }

func (t extractTextTool) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var input timeoutArg
	if err := decode(&input, args); err != nil {
		return "", err
	}
	driver, err := t.b.driverFor()
	if err != nil {
		t.b.op("browser_extract_text", "", "error")
		return "", err
	}
	runCtx, cancel := context.WithTimeout(ctx, t.b.timeoutFor(input.TimeoutSeconds))
	defer cancel()
	text, err := driver.Text(runCtx)
	if err != nil {
		t.b.op("browser_extract_text", "", "error")
		return "", fmt.Errorf("не удалось прочитать страницу: %w", err)
	}
	t.b.op("browser_extract_text", "", "done")
	text = strings.TrimSpace(text)
	runes := []rune(text)
	if len(runes) > maxTextRunes {
		text = string(runes[:maxTextRunes]) + "\n… текст обрезан"
	}
	if strings.TrimSpace(text) == "" {
		return "(страница без видимого текста)", nil
	}
	return text, nil
}

// clickTool clicks one element of the page, behind a confirmation.
type clickTool struct{ toolBase }

func (clickTool) Name() string { return "browser_click" }

func (clickTool) Description() string {
	return "Кликнуть по элементу текущей страницы (только после подтверждения пользователем). Аргументы: selector — CSS-селектор элемента; timeout_seconds — лимит времени (по умолчанию 30)."
}

func (clickTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"selector":        map[string]any{"type": "string", "description": "CSS-селектор элемента"},
			"timeout_seconds": map[string]any{"type": "integer", "description": "лимит времени в секундах (по умолчанию 30)"},
		},
		"required": []string{"selector"},
	}
}

func (clickTool) Internet() bool { return true }

func (t clickTool) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Selector string `json:"selector"`
		timeoutArg
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	selector := strings.TrimSpace(input.Selector)
	if selector == "" {
		return "", errors.New("не передан аргумент selector")
	}
	approved, err := t.b.confirm(fmt.Sprintf("Клик в браузере по элементу: %s", clip(selector, 300)))
	if err != nil {
		t.b.op("browser_click", selector, "error")
		return "", fmt.Errorf("подтверждение: %w", err)
	}
	if !approved {
		t.b.op("browser_click", selector, "denied")
		return fmt.Sprintf("пользователь не подтвердил клик по элементу: %s", selector), nil
	}
	driver, err := t.b.driverFor()
	if err != nil {
		t.b.op("browser_click", selector, "error")
		return "", err
	}
	runCtx, cancel := context.WithTimeout(ctx, t.b.timeoutFor(input.TimeoutSeconds))
	defer cancel()
	if err := driver.Click(runCtx, selector); err != nil {
		t.b.op("browser_click", selector, "error")
		return "", fmt.Errorf("не удалось кликнуть по %q: %w", selector, err)
	}
	t.b.op("browser_click", selector, "done")
	return fmt.Sprintf("клик выполнен: %s", selector), nil
}

// evaluateTool runs JavaScript on the page, behind a confirmation.
type evaluateTool struct{ toolBase }

func (evaluateTool) Name() string { return "browser_evaluate" }

func (evaluateTool) Description() string {
	return "Выполнить JavaScript на текущей странице (только после подтверждения пользователем; результат возвращается как текст). Аргументы: script — код JavaScript; timeout_seconds — лимит времени (по умолчанию 30)."
}

func (evaluateTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"script":          map[string]any{"type": "string", "description": "код JavaScript"},
			"timeout_seconds": map[string]any{"type": "integer", "description": "лимит времени в секундах (по умолчанию 30)"},
		},
		"required": []string{"script"},
	}
}

func (evaluateTool) Internet() bool { return true }

func (t evaluateTool) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Script string `json:"script"`
		timeoutArg
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	script := input.Script
	if strings.TrimSpace(script) == "" {
		return "", errors.New("не передан аргумент script")
	}
	approved, err := t.b.confirm(fmt.Sprintf("Выполнить в странице JavaScript: %s", clip(script, 300)))
	if err != nil {
		t.b.op("browser_evaluate", script, "error")
		return "", fmt.Errorf("подтверждение: %w", err)
	}
	if !approved {
		t.b.op("browser_evaluate", script, "denied")
		return "пользователь не подтвердил выполнение JavaScript", nil
	}
	driver, err := t.b.driverFor()
	if err != nil {
		t.b.op("browser_evaluate", script, "error")
		return "", err
	}
	runCtx, cancel := context.WithTimeout(ctx, t.b.timeoutFor(input.TimeoutSeconds))
	defer cancel()
	result, err := driver.Evaluate(runCtx, script)
	if err != nil {
		t.b.op("browser_evaluate", script, "error")
		return "", fmt.Errorf("не удалось выполнить скрипт: %w", err)
	}
	t.b.op("browser_evaluate", script, "done")
	return clipOutput(result), nil
}

// clipOutput caps a long evaluation result for the model.
func clipOutput(text string) string {
	runes := []rune(text)
	if len(runes) <= maxTextRunes {
		return text
	}
	return string(runes[:maxTextRunes]) + "\n… результат обрезан"
}
