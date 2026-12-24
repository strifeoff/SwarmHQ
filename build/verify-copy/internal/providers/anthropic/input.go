// This file folds the conversation into the request body of the Messages API:
// the system messages become the system field, the chat history becomes the
// messages with their content blocks, and the tool specs become tool
// declarations. Tool results ride as user messages with tool_result blocks.
package anthropic

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	"agentum/internal/core"
)

// request is one /v1/messages request of the Messages API wire form.
type request struct {
	Model     string           `json:"model"`
	MaxTokens int              `json:"max_tokens"`
	Stream    bool             `json:"stream"`
	System    string           `json:"system,omitempty"`
	Messages  []map[string]any `json:"messages"`
	Tools     []map[string]any `json:"tools,omitempty"`
	// Thinking carries the extended-thinking block when the role asks for a
	// reasoning effort: {"type": "enabled", "budget_tokens": N}. Absent means
	// the model answers without thinking. The budget always stays below
	// max_tokens, which the API demands.
	Thinking *thinkingBlock `json:"thinking,omitempty"`
}

// thinkingBlock is the enabled extended-thinking parameter of the Messages
// API with its token budget.
type thinkingBlock struct {
	Type         string `json:"type"`
	BudgetTokens int    `json:"budget_tokens"`
}

// thinkingBudget maps the reasoning effort levels to thinking budgets, the
// way the Claude API scales them; it stays well below defaultMaxTokens so
// the extended thinking always fits.
var thinkingBudget = map[string]int{
	"minimal": 1024,
	"low":     2048,
	"medium":  8192,
	"high":    16384,
}

// buildRequest folds the messages and the tool specs into one request body.
// The system messages lead the system field; the rest keeps its order. The
// API demands the roles to alternate, so consecutive messages of the same
// role are merged into one. The reasoning effort of the context becomes the
// extended-thinking block when it is one the levels know.
func buildRequest(model string, messages []core.Message, tools []core.ToolSpec, stream bool, effort string) request {
	var system []string
	messagesOut := make([]map[string]any, 0, len(messages))
	// Consecutive messages of the same role merge into one: the API demands
	// the roles to alternate, and the tool loop produces tool results one
	// after another.
	appendMessage := func(role string, content []map[string]any) {
		if len(content) == 0 {
			return
		}
		if n := len(messagesOut); n > 0 && messagesOut[n-1]["role"] == role {
			prev, _ := messagesOut[n-1]["content"].([]map[string]any)
			messagesOut[n-1]["content"] = append(prev, content...)
			return
		}
		messagesOut = append(messagesOut, map[string]any{"role": role, "content": content})
	}
	for _, m := range messages {
		switch m.Role {
		case "system", "developer":
			if strings.TrimSpace(m.Content) != "" {
				system = append(system, m.Content)
			}
		case "assistant":
			var content []map[string]any
			if text := strings.TrimSpace(m.Content); text != "" || len(m.Images) > 0 {
				content = append(content, imageParts(text, m.Images)...)
			}
			for _, call := range m.ToolCalls {
				input := json.RawMessage(strings.TrimSpace(string(call.Arguments)))
				if len(input) == 0 {
					input = json.RawMessage("{}")
				}
				content = append(content, map[string]any{"type": "tool_use", "id": call.ID, "name": call.Name, "input": input})
			}
			appendMessage("assistant", content)
		case "tool":
			appendMessage("user", []map[string]any{{
				"type":        "tool_result",
				"tool_use_id": m.ToolCallID,
				"content":     m.Content,
			}})
		default: // user and anything unknown rides as a user message.
			appendMessage("user", imageParts(m.Content, m.Images))
		}
	}
	return request{
		Model:     model,
		MaxTokens: defaultMaxTokens,
		Stream:    stream,
		System:    strings.Join(system, "\n\n"),
		Messages:  messagesOut,
		Tools:     convertTools(tools),
		Thinking:  thinkingFor(effort),
	}
}

// thinkingFor builds the extended-thinking block of one effort level; a nil
// result leaves the model to answer without thinking.
func thinkingFor(effort string) *thinkingBlock {
	budget, ok := thinkingBudget[effort]
	if !ok {
		return nil
	}
	return &thinkingBlock{Type: "enabled", BudgetTokens: budget}
}

// imageParts folds one message content into content blocks: the text as a
// text block, and every image as a base64 source block when it is a data URL.
func imageParts(text string, images []string) []map[string]any {
	var parts []map[string]any
	if strings.TrimSpace(text) != "" {
		parts = append(parts, map[string]any{"type": "text", "text": text})
	}
	for _, img := range images {
		if block, ok := imageBlock(img); ok {
			parts = append(parts, block)
		}
	}
	return parts
}

// imageBlock turns a data URL ("data:<media>;base64,<payload>") into the
// image source block of the API; anything else is skipped.
func imageBlock(dataURL string) (map[string]any, bool) {
	const prefix = "data:"
	if !strings.HasPrefix(strings.ToLower(dataURL), prefix) {
		return nil, false
	}
	rest := dataURL[len(prefix):]
	semi := strings.Index(rest, ";")
	comma := strings.Index(rest, ",")
	if semi < 0 || comma < 0 || comma < semi || !strings.HasSuffix(rest[:comma], ";base64") {
		return nil, false
	}
	media := rest[:semi]
	payload, err := base64.StdEncoding.DecodeString(rest[comma+1:])
	if err != nil {
		return nil, false
	}
	return map[string]any{
		"type":   "image",
		"source": map[string]any{"type": "base64", "media_type": media, "data": string(payload)},
	}, true
}

// convertTools maps the tool specs to the tool declarations of the Messages
// API: the JSON Schema of the parameters travels as input_schema.
func convertTools(tools []core.ToolSpec) []map[string]any {
	if len(tools) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		schema := t.Function.Parameters
		if len(schema) == 0 {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, map[string]any{
			"name":         t.Function.Name,
			"description":  t.Function.Description,
			"input_schema": schema,
		})
	}
	return out
}
