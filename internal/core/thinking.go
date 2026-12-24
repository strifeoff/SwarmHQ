package core

import (
	"context"
	"sync"
	"unicode/utf8"
)

type localReasoningKey struct{}
type thinkingKey struct{}

// The registry opts in per resolved destination, including each fallback.
func WithLocalReasoning(ctx context.Context) context.Context {
	return context.WithValue(ctx, localReasoningKey{}, true)
}

// ThinkingBuffer belongs to one active attempt. It never feeds the message
// accumulator, tools, journal, storage or the supervisor's model.
type ThinkingBuffer struct {
	mu      sync.Mutex
	tail    []byte
	ignored bool
}
type ThinkingPreview struct {
	Text    string `json:",omitempty"`
	Loop    bool   `json:",omitempty"`
	Ignored bool   `json:",omitempty"`
}

func WithThinkingBuffer(ctx context.Context, b *ThinkingBuffer) context.Context {
	return context.WithValue(ctx, thinkingKey{}, b)
}

const thinkingLimit = 16 << 10

func StreamReasoning(ctx context.Context, part string) {
	if ctx == nil || part == "" {
		return
	}
	StreamActivity(ctx, "thinking", len(part))
	if ctx.Value(localReasoningKey{}) != true || ctx.Err() != nil {
		return
	}
	b, _ := ctx.Value(thinkingKey{}).(*ThinkingBuffer)
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ignored = b.ignored || Reasoning(ctx) == "none"
	if len(part) >= thinkingLimit {
		b.tail = b.tail[:0]
		part = part[len(part)-thinkingLimit:]
	}
	b.tail = append(b.tail, part...)
	if len(b.tail) > thinkingLimit {
		b.tail = b.tail[len(b.tail)-thinkingLimit:]
	}
	for len(b.tail) > 0 && !utf8.RuneStart(b.tail[0]) {
		b.tail = b.tail[1:]
	}
}

func (b *ThinkingBuffer) Snapshot() ThinkingPreview {
	b.mu.Lock()
	t := ThinkingPreview{Text: string(b.tail), Ignored: b.ignored}
	b.mu.Unlock()
	t.Loop = RepeatedTail(t.Text)
	return t
}

// Require four nontrivial, verbatim repeats. Ignore whitespace and dividers.
func RepeatedTail(s string) bool {
	for n := 48; n <= min(2048, len(s)/4); n++ {
		block := s[len(s)-n:]
		if s[len(s)-2*n:len(s)-n] != block || s[len(s)-4*n:len(s)-2*n] != s[len(s)-2*n:] {
			continue
		}
		distinct := map[rune]bool{}
		for _, r := range block {
			distinct[r] = true
		}
		if len(distinct) >= 12 {
			return true
		}
	}
	return false
}
