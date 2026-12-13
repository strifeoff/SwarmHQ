package builtin

import (
	"context"
	"encoding/json"
	"errors"

	"agentum/internal/core"
)

// echoTool returns its argument unchanged. It exists to exercise the agent loop
// end to end without any external service, and is enabled with -demo-tools.
type echoTool struct{}

// NewEcho creates the demo tool echo, which returns its argument text without
// changes. Both the CLI and the web interface register it under -demo-tools.
func NewEcho() core.Tool { return echoTool{} }

func (echoTool) Name() string { return "echo" }

func (echoTool) Description() string {
	return "Вернуть переданный текст без изменений. Аргумент text — строка."
}

func (echoTool) Parameters() map[string]any {
	return map[string]any{
		"type":       "object",
		"properties": map[string]any{"text": map[string]any{"type": "string", "description": "текст для повторения"}},
		"required":   []string{"text"},
	}
}

func (echoTool) Run(_ context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Text string `json:"text"`
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	if input.Text == "" {
		return "", errors.New("не передан аргумент text")
	}
	return input.Text, nil
}
