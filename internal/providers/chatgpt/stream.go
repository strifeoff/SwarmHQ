// This file implements the streaming half of the client: the /responses
// request, the Server-Sent Event parsing of the Responses API events, and
// the fragments and usage they turn into core.StreamEvent values.
package chatgpt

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
// usage, onUsage receives the exact token counts. onUsage may be nil.
func (c *Client) ChatStreamUsage(ctx context.Context, model string, messages []core.Message, tools []core.ToolSpec, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error {
	if onEvent == nil {
		return errors.New("chatgpt: ChatStream requires an event callback")
	}
	body := buildRequest(model, messages, tools, true)
	// The reasoning effort of the role rides the context; the Responses API
	// takes it as a reasoning object, and models without reasoning simply
	// ignore or refuse it like any other parameter.
	if effort := core.Reasoning(ctx); effort != "" {
		body.Reasoning = &struct {
			Effort string `json:"effort"`
		}{Effort: effort}
	}
	ctx, onEvent, stop := core.GuardProvider(ctx, onEvent)
	defer stop()
	resp, err := c.do(ctx, http.MethodPost, "/responses", body, "text/event-stream", c.stream)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("chatgpt: POST /responses: %s: %s", resp.Status, errorText(detail))
	}
	// The subscription backend may omit the Content-Type header entirely, so
	// the header cannot decide the form of the answer: the first meaningful
	// byte does. A buffered JSON answer starts with '{'; the Server-Sent
	// Event stream starts with "event:" (or a ':' comment).
	buffered := bufio.NewReader(resp.Body)
	peek, err := buffered.Peek(1)
	if err == nil && peek[0] == '{' {
		return completeOnce(buffered, onEvent, onUsage)
	}
	return readStream(ctx, buffered, onEvent, onUsage)
}

// errorText pulls the human sentence out of a failure body: the backend
// answers with {"detail":..., "error":{"message":...}} shapes, and anything
// else falls back to its first line.
func errorText(b []byte) string {
	var doc struct {
		Detail string `json:"detail"`
		Error  struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(b, &doc); err == nil {
		if doc.Error.Message != "" {
			return doc.Error.Message
		}
		if doc.Detail != "" {
			return doc.Detail
		}
	}
	return strings.TrimSpace(firstLine(string(b)))
}

// readEvents parses the Server-Sent Event stream of the Responses API: the
// text deltas, the function-call items and their argument deltas, and the
// completion that carries the usage. Unknown event types are skipped, and a
// stream that ends before its completion is an error, like a half answer.
func readEvents(body io.Reader, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error {
	return readStream(nil, body, onEvent, onUsage)
}
func readStream(ctx context.Context, body io.Reader, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error {
	st := &streamState{onEvent: onEvent, onUsage: onUsage, items: map[string]int{}}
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
			// event:, id:, retry: and unknown fields are not needed here.
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("chatgpt: read stream: %w", err)
	}
	if len(data) > 0 {
		if err := st.payload(data); err != nil {
			return err
		}
	}
	if st.fragments == 0 {
		return errors.New("chatgpt: пустой стрим")
	}
	if !st.finished {
		return errors.New("chatgpt: стрим завершился до окончания ответа")
	}
	return nil
}

// streamState folds the response events and records how the stream ended.
type streamState struct {
	ctx       context.Context
	onEvent   func(core.StreamEvent) error
	onUsage   func(openai.Usage)
	items     map[string]int
	next      int
	fragments int
	finished  bool
	reported  bool
}

// responseItem is one output item of a response event.
type responseItem struct {
	Type   string `json:"type"`
	ID     string `json:"id"`
	CallID string `json:"call_id"`
	Name   string `json:"name"`
}

// responseError is the failure of a failed response.
type responseError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// responseUsage is the token accounting of a completed response.
type responseUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// responseBody is the response object carried by the stream events.
type responseBody struct {
	Status string         `json:"status"`
	Error  *responseError `json:"error"`
	Usage  responseUsage  `json:"usage"`
}

// responseEvent is one event payload of the Responses API stream.
type responseEvent struct {
	Type     string        `json:"type"`
	Delta    string        `json:"delta"`
	ItemID   string        `json:"item_id"`
	Item     *responseItem `json:"item"`
	Response *responseBody `json:"response"`
}

// payload folds one event into fragments.
func (st *streamState) payload(data []byte) error {
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}
	var ev responseEvent
	if err := json.Unmarshal(data, &ev); err != nil {
		// A fragment that does not parse is skipped, not fatal: the backend
		// may add event fields the client does not know.
		return nil
	}
	switch ev.Type {
	case "response.reasoning_text.delta", "response.reasoning_summary_text.delta":
		if ev.Delta != "" {
			core.StreamActivity(st.ctx, "thinking", len(ev.Delta))
		}
		return nil
	case "response.output_text.delta":
		st.fragments++
		return st.onEvent(core.StreamEvent{Kind: core.EventText, Text: ev.Delta})
	case "response.output_item.added":
		if ev.Item == nil || ev.Item.Type != "function_call" {
			return nil
		}
		idx := st.next
		st.next++
		st.items[ev.Item.ID] = idx
		st.fragments++
		return st.onEvent(core.StreamEvent{Kind: core.EventToolCall, Index: idx, ID: ev.Item.CallID, Name: ev.Item.Name})
	case "response.function_call_arguments.delta":
		idx, ok := st.items[ev.ItemID]
		if !ok {
			return nil
		}
		st.fragments++
		return st.onEvent(core.StreamEvent{Kind: core.EventToolCall, Index: idx, Arguments: ev.Delta})
	case "response.completed":
		return st.finish(ev.Response, "stop")
	case "response.incomplete":
		return st.finish(ev.Response, "length")
	case "response.failed":
		message := "запрос не выполнен"
		if ev.Response != nil && ev.Response.Error != nil && ev.Response.Error.Message != "" {
			message = ev.Response.Error.Message
		}
		st.finished = true
		return fmt.Errorf("chatgpt: %s", message)
	default:
		return nil
	}
}

// finish closes the stream: the usage is reported once, then the done event.
func (st *streamState) finish(resp *responseBody, reason string) error {
	st.finished = true
	if resp != nil && !st.reported && st.onUsage != nil && (resp.Usage.InputTokens > 0 || resp.Usage.OutputTokens > 0) {
		st.reported = true
		st.onUsage(openai.Usage{PromptTokens: resp.Usage.InputTokens, CompletionTokens: resp.Usage.OutputTokens})
	}
	st.fragments++
	return st.onEvent(core.StreamEvent{Kind: core.EventDone, FinishReason: reason})
}

// completeOnce folds a buffered (non-streamed) answer into the same events.
func completeOnce(body io.Reader, onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error {
	b, err := io.ReadAll(io.LimitReader(body, maxResponse+1))
	if err != nil {
		return err
	}
	if len(b) > maxResponse {
		return errors.New("chatgpt: ответ слишком велик")
	}
	var doc struct {
		Output []struct {
			Type    string `json:"type"`
			CallID  string `json:"call_id"`
			Name    string `json:"name"`
			Args    string `json:"arguments"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return fmt.Errorf("chatgpt: decode response: %w", err)
	}
	fragments := 0
	for _, item := range doc.Output {
		switch item.Type {
		case "message":
			for _, part := range item.Content {
				if part.Type == "output_text" && part.Text != "" {
					fragments++
					if err := onEvent(core.StreamEvent{Kind: core.EventText, Text: part.Text}); err != nil {
						return err
					}
				}
			}
		case "function_call":
			fragments++
			if err := onEvent(core.StreamEvent{Kind: core.EventToolCall, ID: item.CallID, Name: item.Name, Arguments: item.Args}); err != nil {
				return err
			}
		}
	}
	if onUsage != nil && (doc.Usage.InputTokens > 0 || doc.Usage.OutputTokens > 0) {
		onUsage(openai.Usage{PromptTokens: doc.Usage.InputTokens, CompletionTokens: doc.Usage.OutputTokens})
	}
	if fragments == 0 {
		return errors.New("chatgpt: пустой ответ")
	}
	fragments++
	return onEvent(core.StreamEvent{Kind: core.EventDone, FinishReason: "stop"})
}

// firstLine trims a body to its first line for the error message.
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
