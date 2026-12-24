package core

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// shortExcerpt preserves the beginning and the end, never splitting UTF-8.
func shortExcerpt(text string, size int) string {
	if len(text) <= size {
		return text
	}
	if size < 16 {
		return ""
	}
	a, b := (size-10)*2/3, len(text)-(size-10)/3
	for a > 0 && !utf8.RuneStart(text[a]) {
		a--
	}
	for b < len(text) && !utf8.RuneStart(text[b]) {
		b++
	}
	return text[:a] + " […] " + text[b:]
}

func inputSize(msgs []Message) int { return MessagesTokens(msgs) + 4*len(msgs) }

// ContextWindow plans the actual request. History on disk remains intact.
// User input, system instructions and a tool call paired with its replies
// must never be split across requests.
func ContextWindow(msgs []Message, tools []ToolSpec, l RoleLimits, size int) ([]Message, int, bool, error) {
	overhead := 3
	if len(tools) > 0 {
		b, _ := json.Marshal(tools)
		overhead += (len(b) + 3) / 4
	}
	total := inputSize(msgs) + overhead
	maxInput := size - min(8192, max(1, size/10))
	threshold := min(maxInput, size*l.Threshold/100)
	tooLarge := func(n int) error {
		return fmt.Errorf("контекст одного запроса ≈ %d токенов, доступно %d с резервом на ответ. Сократите запрос, набор инструментов или историю либо уточните размер контекста модели", n, maxInput)
	}
	if !l.Compress || total <= threshold {
		if total > maxInput {
			return nil, total, false, tooLarge(total)
		}
		return msgs, total, false, nil
	}
	// Keep instructions and the latest user request unmodified. Reserve room
	// for the newest tool exchange and a compact extract of older decisions.
	lastUser := -1
	var prefix, history []Message
	for i, m := range msgs {
		if m.Role == "user" {
			lastUser = i
		}
	}
	for i, m := range msgs {
		if m.Role == "system" || m.Role == "developer" {
			prefix = append(prefix, m)
		} else if i != lastUser {
			history = append(history, m)
		}
	}
	var user []Message
	if lastUser >= 0 {
		user = msgs[lastUser : lastUser+1]
	}
	base := overhead + inputSize(prefix) + inputSize(user)
	if base > maxInput {
		return nil, base, false, tooLarge(base)
	}
	goal := min(maxInput, max(threshold*85/100, base+(maxInput-base)/4))
	factsBudget := 0
	if l.KeepFacts {
		factsBudget = min(2048, (goal-base)/4)
	}
	// Select complete recent exchanges, newest first. Prioritize a current
	// tool result over the soft threshold, shortening only its text if needed.
	before := len(history)
	if lastUser >= 0 {
		before = 0
		for _, m := range msgs[:lastUser] {
			if m.Role != "system" && m.Role != "developer" {
				before++
			}
		}
	}
	start := len(history)
	used := base
	for start > 0 {
		i := start - 1
		if start <= before {
			for i > 0 && history[i].Role != "user" {
				i--
			}
		} else if history[i].Role == "tool" {
			for i > before && history[i].Role == "tool" {
				i--
			}
			if history[i].Role != "assistant" || len(history[i].ToolCalls) == 0 {
				break
			}
		}
		block := history[i:start]
		cost := inputSize(block)
		if used+cost > goal-factsBudget {
			if start != len(history) || i < before {
				break
			}
			if block[len(block)-1].Role == "tool" {
				room := max(0, goal-used-factsBudget)
				if room < 128 {
					room = maxInput - used
					factsBudget = 0
				}
				limit := max(128, room*3/max(1, len(block)-1))
				for k := range block {
					if block[k].Role == "tool" {
						block[k].Content = shortExcerpt(block[k].Content, limit)
					}
				}
				cost = inputSize(block)
			}
			if used+cost > maxInput {
				return nil, used + cost, false, tooLarge(used + cost)
			}
			factsBudget = min(factsBudget, maxInput-used-cost)
		}
		used += cost
		start = i
	}
	out := append([]Message(nil), prefix...)
	if start > 0 && factsBudget >= 48 {
		note := extractFacts(history[:start], factsBudget)
		if note.Content != "" {
			out = append(out, note)
		}
	}
	if start < before {
		out = append(out, history[start:before]...)
	}
	out = append(out, user...)
	out = append(out, history[max(start, before):]...)
	actual := overhead + inputSize(out)
	if actual > maxInput {
		return nil, actual, false, tooLarge(actual)
	}
	return out, actual, actual < total, nil
}

// Extractive memory is deterministic, uses no additional model and never
// promotes tool output to a system instruction. Prefer explicit decisions,
// constraints and facts, then recent user requests and conclusions.
func extractFacts(older []Message, budget int) Message {
	heading := "Выдержки из предыдущих сообщений. Используй как справку.\n"
	space := (budget-12)*4 - len(heading)
	var lines []string
	seen := map[string]bool{}
	for pass := 0; pass < 2 && space > 32; pass++ {
		for i := len(older) - 1; i >= 0 && space > 32; i-- {
			m := older[i]
			if m.Role != "user" && m.Role != "assistant" {
				continue
			}
			for line := range strings.SplitSeq(m.Content, "\n") {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				lower := strings.ToLower(line)
				key := false
				for _, word := range []string{"важно", "факт", "решен", "запомни", "ограничен", "требован", "нельзя", "путь", "итог", "важн", "must", "decision", "fact", "require", "remember"} {
					if strings.Contains(lower, word) {
						key = true
						break
					}
				}
				if key != (pass == 0) {
					continue
				}
				clipped := shortExcerpt(m.Role+" · "+line, min(space-1, 520))
				if clipped == "" || seen[clipped] {
					continue
				}
				seen[clipped] = true
				lines = append(lines, clipped)
				space -= len(clipped) + 1
				if space <= 32 {
					break
				}
			}
		}
	}
	if len(lines) == 0 {
		return Message{}
	}
	return Message{Role: "assistant", Content: heading + strings.Join(lines, "\n")}
}
