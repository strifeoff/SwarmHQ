package core

// This file implements the wire form of a chat message. A plain message keeps
// the shape OpenAI-compatible APIs expect: a string content. A message that
// carries images is sent as an array of content parts — the multimodal form
// the screen capability pack uses to ask a vision model about a capture.

import "encoding/json"

// MarshalJSON writes the message in the OpenAI wire format. Messages without
// images marshal exactly as the plain struct shape would; messages with images
// replace the string content with the array-of-parts form.
func (m Message) MarshalJSON() ([]byte, error) {
	if len(m.Images) == 0 {
		return json.Marshal(struct {
			Role       string     `json:"role"`
			Content    string     `json:"content"`
			ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
			ToolCallID string     `json:"tool_call_id,omitempty"`
		}{m.Role, m.Content, m.ToolCalls, m.ToolCallID})
	}
	parts := make([]map[string]any, 0, len(m.Images)+1)
	if m.Content != "" {
		parts = append(parts, map[string]any{"type": "text", "text": m.Content})
	}
	for _, img := range m.Images {
		parts = append(parts, map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": img},
		})
	}
	out := map[string]any{"role": m.Role, "content": parts}
	if len(m.ToolCalls) > 0 {
		out["tool_calls"] = m.ToolCalls
	}
	if m.ToolCallID != "" {
		out["tool_call_id"] = m.ToolCallID
	}
	return json.Marshal(out)
}
