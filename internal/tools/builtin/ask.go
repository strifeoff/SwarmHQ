package builtin

// askTool asks the user a question and returns the answer as the tool result.
// The question travels to the interface, which shows a dialog and waits; the
// call blocks meanwhile. It is how a role — the orchestrator above all — asks
// for what it does not know instead of guessing.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"agentum/internal/core"
)

// AskFunc delivers one question to the user and returns the answer. The
// options are the ready answers the interface can offer as buttons the user
// clicks; an empty or nil slice asks the open question only.
type AskFunc func(question string, options []string) (string, error)

// MaxAskOptions bounds how many ready answers one question may carry: the
// dialog stays clickable, and the model cannot turn the question into a form.
const MaxAskOptions = 6

// NewAskUser creates the tool ask_user around the delivery function. A nil
// function leaves the tool present but unable to ask, which reads clearly in
// the tool result rather than missing from the tool list.
func NewAskUser(ask AskFunc) core.Tool { return askTool{ask: ask} }

type askTool struct{ ask AskFunc }

func (askTool) Name() string { return "ask_user" }

func (askTool) Description() string {
	return "Задать пользователю один вопрос и дождаться его ответа. Аргументы: question — текст вопроса; options — необязательный список готовых вариантов ответа (2–6 коротких строк), которые пользователь выберет нажатием кнопки. Не перечисляй варианты в тексте вопроса — передавай их аргументом options; свободный ввод остаётся доступен всегда. Результат — ответ пользователя (ровно один из вариантов или его собственный текст)."
}

func (askTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"question": map[string]any{"type": "string", "description": "вопрос пользователю"},
			"options": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"maxItems":    MaxAskOptions,
				"description": "готовые варианты ответа для кнопок (не более 6); пользователь может выбрать один или ввести свой",
			},
		},
		"required": []string{"question"},
	}
}

func (t askTool) Run(_ context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Question string   `json:"question"`
		Options  []string `json:"options"`
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	question := strings.TrimSpace(input.Question)
	if question == "" {
		return "", errors.New("не передан аргумент question")
	}
	options, err := normalizeOptions(input.Options)
	if err != nil {
		return "", err
	}
	if t.ask == nil {
		return "", errors.New("вопросы пользователю недоступны в этом запуске")
	}
	return t.ask(question, options)
}

// normalizeOptions cleans the ready answers: trims the spaces, drops the empty
// and duplicate entries, and refuses more than MaxAskOptions of them, so the
// dialog stays a handful of buttons. A question without options returns nil,
// the open question the interface asks as text.
func normalizeOptions(raw []string) ([]string, error) {
	cleaned := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, option := range raw {
		option = strings.TrimSpace(option)
		if option == "" || seen[option] {
			continue
		}
		seen[option] = true
		cleaned = append(cleaned, option)
	}
	if len(cleaned) == 0 {
		return nil, nil
	}
	if len(cleaned) > MaxAskOptions {
		return nil, fmt.Errorf("вариантов ответа слишком много: %d при лимите %d", len(cleaned), MaxAskOptions)
	}
	return cleaned, nil
}
