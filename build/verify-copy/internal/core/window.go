package core

// bytesPerToken is the rough token density used for window accounting: one
// token per four bytes.
const bytesPerToken = 4

// EstimateTokens approximates the token count of text as one token per four
// bytes. The estimate is deliberately rough and biased upwards for scripts that
// need more than one byte per character: an overestimate only wastes a little
// context, while an underestimate makes the server reject the request.
func EstimateTokens(text string) int { return (len(text) + bytesPerToken - 1) / bytesPerToken }

// MessagesTokens estimates the tokens of a whole message list, counting role,
// content, tool results, and requested tool calls.
func MessagesTokens(messages []Message) int {
	total := 0
	for _, m := range messages {
		total += messageTokens(m)
	}
	return total
}

// FitWindow returns the newest part of messages that fits the token budget.
// System messages are always kept. The rest is dropped one user turn at a time,
// oldest turn first, where a turn starts at a user message and ends just before
// the next one. Dropping whole turns keeps tool results attached to the
// assistant message that asked for them. The newest turn is always kept, even
// when it alone exceeds the budget, and a budget of zero or less disables the
// limit.
func FitWindow(messages []Message, budget int) []Message {
	if budget <= 0 || MessagesTokens(messages) <= budget {
		return append([]Message(nil), messages...)
	}
	kept := make([]bool, len(messages))
	for i := range messages {
		kept[i] = true
	}
	starts := make([]int, 0, len(messages))
	for i, m := range messages {
		if m.Role == "system" {
			kept[i] = true
			continue
		}
		if m.Role == "user" {
			starts = append(starts, i)
		}
	}
	total := MessagesTokens(messages)
	for len(starts) > 1 && total > budget {
		next := starts[1]
		dropped := 0
		for i := starts[0]; i < next; i++ {
			kept[i] = false
			dropped += messageTokens(messages[i])
		}
		total -= dropped
		starts = starts[1:]
	}
	window := make([]Message, 0, len(messages))
	for i, m := range messages {
		if kept[i] {
			window = append(window, m)
		}
	}
	return window
}

// messageTokens estimates the tokens of one message.
func messageTokens(m Message) int {
	total := EstimateTokens(m.Role) + EstimateTokens(m.Content) + EstimateTokens(m.ToolCallID)
	for _, call := range m.ToolCalls {
		total += EstimateTokens(call.Name) + EstimateTokens(call.ID) + EstimateTokens(string(call.Arguments))
	}
	// An image is counted as one fixed estimate: its data URL can be megabytes
	// long, and counting the bytes would starve the window with encoding noise.
	total += len(m.Images) * imageTokens
	return total
}

// imageTokens is the rough token cost one attached image carries in the window
// accounting. It is deliberately coarse: the estimate only has to keep the
// window from overflowing.
const imageTokens = 1024
