// This file implements the streaming half of the client: Server-Sent Event
// parsing, the fragments it turns into core.StreamEvent values, and the token
// usage servers may report alongside the completion.
package openai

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
)

// ChatStream requests a streamed chat completion and reports every fragment
// through onEvent until the stream ends. Servers that ignore "stream" and answer
// with a single JSON body are supported too. A stream that breaks before it
// announces completion is reported as an error rather than as a partial answer,
// and cancelling the context stops the request.
func (c *Client) ChatStream(ctx context.Context, model string, messages []core.Message, tools []core.ToolSpec, onEvent func(core.StreamEvent) error) error {
	return c.ChatStreamUsage(ctx, model, messages, tools, onEvent, nil)
}

// ChatStreamUsage is ChatStream with one addition: when the server includes a
// "usage" object in the stream or in a buffered answer, onUsage receives the
// reported token counts. onUsage may be nil, and servers that report no usage
// simply never call it.
func (c *Client) ChatStreamUsage(ctx context.Context, model string, messages []core.Message, tools []core.ToolSpec, onEvent func(core.StreamEvent) error, onUsage func(Usage)) error {
	if onEvent == nil {
		return errors.New("openai: ChatStream requires an event callback")
	}
	return c.Generate(ctx, model, messages, tools, Sampling{}, onEvent, onUsage)
}

// Sampling is the subset of optional generation parameters forwarded by a node.
type Sampling struct {
	Temperature         *float64 `json:"temperature,omitempty"`
	TopP                *float64 `json:"top_p,omitempty"`
	MaxTokens           int      `json:"max_tokens,omitempty"`
	MaxCompletionTokens int      `json:"max_completion_tokens,omitempty"`
}

func (c *Client) Generate(ctx context.Context, model string, messages []core.Message, tools []core.ToolSpec, sampling Sampling, onEvent func(core.StreamEvent) error, onUsage func(Usage)) error {
	input := struct {
		Sampling
		Model           string          `json:"model"`
		Messages        []core.Message  `json:"messages"`
		Tools           []core.ToolSpec `json:"tools,omitempty"`
		Stream          bool            `json:"stream"`
		ReasoningEffort string          `json:"reasoning_effort,omitempty"`
	}{sampling, model, messages, tools, true, core.Reasoning(ctx)}
	resp, err := c.do(ctx, http.MethodPost, "/chat/completions", input, c.stream)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("openai: %s /chat/completions: %s%s", http.MethodPost, resp.Status, errorDetail(resp.Body))
	}
	if !strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		return completeOnce(resp, onEvent, onUsage)
	}
	return readEvents(resp.Body, onEvent, onUsage)
}

// readEvents parses a Server-Sent Event stream: comment lines and unknown
// fields are skipped, multi-line data is joined, and "[DONE]" ends the stream.
func readEvents(body io.Reader, onEvent func(core.StreamEvent) error, onUsage func(Usage)) error {
	st := &streamState{onEvent: onEvent, onUsage: onUsage}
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
		return fmt.Errorf("openai: read stream: %w", err)
	}
	if len(data) > 0 {
		if err := st.payload(data); err != nil {
			return err
		}
	}
	if st.fragments == 0 {
		return errors.New("openai: empty stream")
	}
	if !st.finished {
		return errors.New("openai: stream ended before completion")
	}
	return nil
}

// streamState folds chunks into events and records how the stream ended.
type streamState struct {
	onEvent   func(core.StreamEvent) error
	onUsage   func(Usage)
	fragments int
	finished  bool
	reported  bool
}

// chunk is one event payload of a chat completion stream.
type chunk struct {
	Choices []struct {
		Delta struct {
			Content   *string `json:"content"`
			ToolCalls []struct {
				// Index is absent on servers that do not number their calls.
				Index    *int   `json:"index"`
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *wireUsage `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// payload handles one event body: "[DONE]" ends the stream, anything else is a
// completion chunk.
func (st *streamState) payload(data []byte) error {
	text := strings.TrimSpace(string(data))
	if text == "" {
		return nil
	}
	if text == "[DONE]" {
		st.finished = true
		return nil
	}
	var c chunk
	if err := json.Unmarshal([]byte(text), &c); err != nil {
		return fmt.Errorf("openai: decode stream chunk: %w", err)
	}
	return st.add(c)
}

// add reports the fragments of one chunk in the order the server sent them.
func (st *streamState) add(c chunk) error {
	if c.Error != nil {
		return fmt.Errorf("openai: stream error: %s", c.Error.Message)
	}
	if c.Usage != nil && st.onUsage != nil && !st.reported {
		// The first usage object wins; servers may repeat it in later chunks.
		st.reported = true
		st.onUsage(Usage{PromptTokens: c.Usage.PromptTokens, CompletionTokens: c.Usage.CompletionTokens})
	}
	for _, choice := range c.Choices {
		if choice.Delta.Content != nil {
			event := core.StreamEvent{Kind: core.EventText, Text: *choice.Delta.Content}
			if err := st.event(event); err != nil {
				return err
			}
		}
		for i, call := range choice.Delta.ToolCalls {
			index := i
			if call.Index != nil {
				index = *call.Index
			}
			event := core.StreamEvent{
				Kind:      core.EventToolCall,
				Index:     index,
				ID:        call.ID,
				Name:      call.Function.Name,
				Arguments: call.Function.Arguments,
			}
			if err := st.event(event); err != nil {
				return err
			}
		}
		if choice.FinishReason != "" && !st.finished {
			st.finished = true
			done := core.StreamEvent{Kind: core.EventDone, FinishReason: choice.FinishReason}
			if err := st.event(done); err != nil {
				return err
			}
		}
	}
	return nil
}

// event counts one reported fragment and hands it to the caller.
func (st *streamState) event(ev core.StreamEvent) error {
	st.fragments++
	return st.onEvent(ev)
}

// completeOnce reports a completion that arrived as one JSON body, which is how
// servers that ignore "stream" answer.
func completeOnce(resp *http.Response, onEvent func(core.StreamEvent) error, onUsage func(Usage)) error {
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return err
	}
	if len(b) > maxResponse {
		return errors.New("openai: response too large")
	}
	var result struct {
		Choices []struct {
			Message struct {
				Content   *string         `json:"content"`
				ToolCalls []core.ToolCall `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage *wireUsage `json:"usage"`
	}
	if err := json.Unmarshal(b, &result); err != nil {
		return fmt.Errorf("openai: decode /chat/completions: %w", err)
	}
	if len(result.Choices) == 0 || (result.Choices[0].Message.Content == nil && len(result.Choices[0].Message.ToolCalls) == 0) {
		return errors.New("openai: missing chat completion content")
	}
	if result.Usage != nil && onUsage != nil {
		onUsage(Usage{PromptTokens: result.Usage.PromptTokens, CompletionTokens: result.Usage.CompletionTokens})
	}
	message := result.Choices[0].Message
	if message.Content != nil {
		if err := onEvent(core.StreamEvent{Kind: core.EventText, Text: *message.Content}); err != nil {
			return err
		}
	}
	for i, call := range message.ToolCalls {
		event := core.StreamEvent{Kind: core.EventToolCall, Index: i, ID: call.ID, Name: call.Name, Arguments: string(call.Arguments)}
		if err := onEvent(event); err != nil {
			return err
		}
	}
	return nil
}
