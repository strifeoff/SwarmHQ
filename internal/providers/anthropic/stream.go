// This file implements the streaming half of the client: the /v1/messages
// request, the Server-Sent Event parsing of the Messages API events, and the
// fragments and usage they turn into core.StreamEvent values.
package anthropic

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"agentum/internal/core"
	"agentum/internal/providers/openai"
)

// ChatStreamUsage is ChatStream with one addition: when the response reports
// usage, onUsage receives the exact token counts. onUsage may be nil. The
// request streams, so a buffered answer is folded by completeOnce.
func (c *Client) ChatStreamUsage(ctx context.Context, model string, messages []core.Message, tools []core.ToolSpec, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error {
	return c.Generate(ctx, model, messages, tools, openai.Sampling{}, onEvent, onUsage)
}

// Generate applies a caller's output ceiling, including any thinking budget.
func (c *Client) Generate(ctx context.Context, model string, messages []core.Message, tools []core.ToolSpec, sampling openai.Sampling, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error {
	if onEvent == nil {
		return errors.New("anthropic: ChatStream requires an event callback")
	}
	body := buildRequest(model, messages, tools, true, core.Reasoning(ctx))
	for _, ceiling := range []int{sampling.MaxTokens, sampling.MaxCompletionTokens} {
		if ceiling > 0 && ceiling < body.MaxTokens {
			body.MaxTokens = ceiling
		}
	}
	if body.Thinking != nil && body.Thinking.BudgetTokens >= body.MaxTokens {
		if body.MaxTokens <= 1024 {
			body.Thinking = nil
		} else {
			body.Thinking.BudgetTokens = body.MaxTokens - 1
		}
	}
	ctx, onEvent, stop := core.GuardProvider(ctx, onEvent)
	defer stop()
	resp, err := c.do(ctx, http.MethodPost, "/v1/messages", body, c.stream)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("anthropic: POST /v1/messages: %s: %s", resp.Status, errorText(detail))
	}
	// The Content-Type decides like with the other APIs: a JSON answer is
	// buffered, the Server-Sent Event stream is read event by event.
	if !strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		return completeOnce(resp.Body, onEvent, onUsage)
	}
	return readStream(ctx, resp.Body, onEvent, onUsage)
}

// errorText pulls the human sentence out of a failure body: the API answers
// with {"type":"error","error":{"type":...,"message":...}}, and anything else
// falls back to its first line.
func errorText(b []byte) string {
	var doc struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(b, &doc); err == nil && doc.Error.Message != "" {
		return doc.Error.Message
	}
	line := strings.TrimSpace(string(b))
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = line[:idx]
	}
	return line
}

// readEvents parses the Server-Sent Event stream of the Messages API: the
// text deltas, the tool-use items with their argument deltas, and the final
// message with the usage. Unknown events are skipped, and a stream that ends
// before message_stop is an error, like a half answer.
func readEvents(body io.Reader, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error {
	return readStream(nil, body, onEvent, onUsage)
}
func readStream(ctx context.Context, body io.Reader, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error {
	st := &streamState{onEvent: onEvent, onUsage: onUsage}
	st.ctx = ctx
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 1<<16), maxStreamLine)
	var data []byte
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		switch {
		case line == "":
			if err := st.payload(data); err != nil {
				return err
			}
			data = nil
		case strings.HasPrefix(line, ":"):
			// A comment or a heartbeat carries nothing to report.
		case strings.HasPrefix(line, "data:"):
			value := strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " ")
			data = append(append(data, value...), '\n')
		default:
			// event:, id: and unknown fields are not needed here: the type
			// travels inside the data JSON.
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("anthropic: read stream: %w", err)
	}
	if len(data) > 0 {
		if err := st.payload(data); err != nil {
			return err
		}
	}
	if st.fragments == 0 {
		return errors.New("anthropic: пустой стрим")
	}
	if !st.finished {
		return errors.New("anthropic: стрим завершился до окончания ответа")
	}
	return nil
}

// streamState folds the response events and records how the stream ended.
type streamState struct {
	ctx       context.Context
	onEvent   func(core.StreamEvent) error
	onUsage   func(openai.Usage)
	fragments int
	finished  bool
	reported  bool
	input     int
	output    int
}

// streamEvent is one event payload of the Messages API stream.
type streamEvent struct {
	Type         string `json:"type"`
	Index        int    `json:"index"`
	ContentBlock struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"content_block"`
	Delta struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		PartialJSON string `json:"partial_json"`
		Thinking    string `json:"thinking"`
	} `json:"delta"`
	Message struct {
		Usage struct {
			InputTokens int `json:"input_tokens"`
		} `json:"usage"`
	} `json:"message"`
	Usage struct {
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
}

// payload folds one event into fragments.
func (st *streamState) payload(data []byte) error {
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}
	var ev streamEvent
	if err := json.Unmarshal(data, &ev); err != nil {
		// A fragment that does not parse is skipped, not fatal: the API may
		// add event fields the client does not know.
		return nil
	}
	switch ev.Type {
	case "content_block_start":
		if ev.ContentBlock.Type != "tool_use" {
			return nil
		}
		st.fragments++
		return st.onEvent(core.StreamEvent{Kind: core.EventToolCall, Index: ev.Index, ID: ev.ContentBlock.ID, Name: ev.ContentBlock.Name})
	case "content_block_delta":
		switch ev.Delta.Type {
		case "thinking_delta":
			if ev.Delta.Thinking != "" {
				core.StreamActivity(st.ctx, "thinking", len(ev.Delta.Thinking))
			}
			return nil
		case "text_delta":
			if ev.Delta.Text == "" {
				return nil
			}
			st.fragments++
			return st.onEvent(core.StreamEvent{Kind: core.EventText, Text: ev.Delta.Text})
		case "input_json_delta":
			st.fragments++
			return st.onEvent(core.StreamEvent{Kind: core.EventToolCall, Index: ev.Index, Arguments: ev.Delta.PartialJSON})
		}
		return nil
	case "message_start":
		st.input = ev.Message.Usage.InputTokens
		return nil
	case "message_delta":
		if ev.Usage.OutputTokens > 0 {
			st.output = ev.Usage.OutputTokens
		}
		return nil
	case "message_stop":
		st.finished = true
		if !st.reported && st.onUsage != nil && (st.input > 0 || st.output > 0) {
			st.reported = true
			st.onUsage(openai.Usage{PromptTokens: st.input, CompletionTokens: st.output})
		}
		st.fragments++
		return st.onEvent(core.StreamEvent{Kind: core.EventDone, FinishReason: "stop"})
	case "error":
		message := strings.TrimSpace(ev.Error.Message)
		if message == "" {
			message = "запрос не выполнен"
		}
		st.finished = true
		return fmt.Errorf("anthropic: %s", message)
	default:
		return nil
	}
}

// completeOnce folds a buffered (non-streamed) answer into the same events.
func completeOnce(body io.Reader, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error {
	b, err := io.ReadAll(io.LimitReader(body, maxResponse+1))
	if err != nil {
		return err
	}
	if len(b) > maxResponse {
		return errors.New("anthropic: ответ слишком велик")
	}
	var doc struct {
		Content []struct {
			Type  string          `json:"type"`
			ID    string          `json:"id"`
			Name  string          `json:"name"`
			Text  string          `json:"text"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return fmt.Errorf("anthropic: decode response: %w", err)
	}
	if doc.Error.Message != "" {
		return fmt.Errorf("anthropic: %s", doc.Error.Message)
	}
	fragments := 0
	for idx, item := range doc.Content {
		switch item.Type {
		case "text":
			if item.Text == "" {
				continue
			}
			fragments++
			if err := onEvent(core.StreamEvent{Kind: core.EventText, Text: item.Text}); err != nil {
				return err
			}
		case "tool_use":
			fragments++
			args, _ := json.Marshal(item.Input)
			if err := onEvent(core.StreamEvent{Kind: core.EventToolCall, Index: idx, ID: item.ID, Name: item.Name, Arguments: string(args)}); err != nil {
				return err
			}
		}
	}
	if fragments == 0 {
		return errors.New("anthropic: пустой ответ")
	}
	if onUsage != nil && (doc.Usage.InputTokens > 0 || doc.Usage.OutputTokens > 0) {
		onUsage(openai.Usage{PromptTokens: doc.Usage.InputTokens, CompletionTokens: doc.Usage.OutputTokens})
	}
	return onEvent(core.StreamEvent{Kind: core.EventDone, FinishReason: "stop"})
}
