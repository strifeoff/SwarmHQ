// This file folds the conversation into the request body of the Responses
// API: the system messages become the instructions, the chat history becomes
// the input items, and the tool specs become function declarations.
package chatgpt

import (
	"strings"

	"agentum/internal/core"
)

// request is one /responses request of the Responses API wire form.
type request struct {
	Model        string           `json:"model"`
	Store        bool             `json:"store"`
	Stream       bool             `json:"stream"`
	Instructions string           `json:"instructions,omitempty"`
	Input        []map[string]any `json:"input"`
	Tools        []map[string]any `json:"tools,omitempty"`
	// Reasoning carries the reasoning effort of the role, when one is set:
	// {"effort": "low"} and friends. Absent means the model decides.
	Reasoning *struct {
		Effort string `json:"effort"`
	} `json:"reasoning,omitempty"`
}

// buildRequest folds the messages and the tool specs into one request body.
// The system messages lead the instructions; the rest keeps its order.
func buildRequest(model string, messages []core.Message, tools []core.ToolSpec, stream bool) request {
	var instructions []string
	input := make([]map[string]any, 0, len(messages))
	for _, m := range messages {
		switch m.Role {
		case "system", "developer":
			if strings.TrimSpace(m.Content) != "" {
				instructions = append(instructions, m.Content)
			}
		case "assistant":
			if text := strings.TrimSpace(m.Content); text != "" || len(m.Images) > 0 {
				parts := messageParts(text, m.Images, "output_text", "input_image")
				if len(parts) > 0 {
					input = append(input, map[string]any{"type": "message", "role": "assistant", "content": parts})
				}
			}
			for _, call := range m.ToolCalls {
				args := strings.TrimSpace(string(call.Arguments))
				if args == "" {
					args = "{}"
				}
				input = append(input, map[string]any{
					"type":      "function_call",
					"call_id":   call.ID,
					"name":      call.Name,
					"arguments": args,
				})
			}
		case "tool":
			input = append(input, map[string]any{
				"type":    "function_call_output",
				"call_id": m.ToolCallID,
				"output":  m.Content,
			})
		default: // user and anything unknown rides as a user message.
			if parts := messageParts(m.Content, m.Images, "input_text", "input_image"); len(parts) > 0 {
				input = append(input, map[string]any{"type": "message", "role": "user", "content": parts})
			}
		}
	}
	return request{
		Model:        model,
		Store:        false,
		Stream:       stream,
		Instructions: strings.Join(instructions, "\n\n"),
		Input:        input,
		Tools:        convertTools(tools),
	}
}

// messageParts folds one message content into content parts: the text in the
// wire part type of the role, and every image as a data URL part.
func messageParts(text string, images []string, textPart, imagePart string) []map[string]any {
	var parts []map[string]any
	if strings.TrimSpace(text) != "" {
		parts = append(parts, map[string]any{"type": textPart, "text": text})
	}
	for _, img := range images {
		parts = append(parts, map[string]any{"type": imagePart, "image_url": img})
	}
	return parts
}

// convertTools maps the tool specs to the function declarations of the
// Responses API.
func convertTools(tools []core.ToolSpec) []map[string]any {
	if len(tools) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		out = append(out, map[string]any{
			"type":        "function",
			"name":        t.Function.Name,
			"description": t.Function.Description,
			"parameters":  t.Function.Parameters,
			"strict":      false,
		})
	}
	return out
}
