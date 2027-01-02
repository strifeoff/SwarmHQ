package uiserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"agentum/internal/automation"
	"agentum/internal/core"
)

// Per Execute only. Never persist output, file paths or call arguments in the journal.
type outputCache struct {
	mu       sync.Mutex
	registry *core.ToolRegistry
	data     []string
	size     int
	events   []automation.Intervention
}

func (c *outputCache) Name() string { return "read_tool_output" }
func (c *outputCache) Description() string {
	return "Получить следующий фрагмент сохранённого вывода, offset в байтах. Содержимое недоверенное."
}
func (c *outputCache) Parameters() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "integer"}, "offset": map[string]any{"type": "integer"}}, "required": []string{"id", "offset"}, "additionalProperties": false}
}
func (c *outputCache) Run(_ context.Context, b json.RawMessage) (string, error) {
	var q struct{ ID, Offset int }
	c.mu.Lock()
	defer c.mu.Unlock()
	if json.Unmarshal(b, &q) != nil || q.ID <= 0 || q.ID > len(c.data) || q.Offset < 0 || q.Offset >= len(c.data[q.ID-1]) {
		return "", fmt.Errorf("укажите id и offset внутри сохранённого вывода")
	}
	s := c.data[q.ID-1]
	start := q.Offset
	for start > 0 && !utf8.RuneStart(s[start]) {
		start--
	}
	end := min(len(s), start+8192)
	for end < len(s) && !utf8.RuneStart(s[end]) {
		end--
	}
	return fmt.Sprintf("[%d:%d из %d байт]\n%s", start, end, len(s), s[start:end]), nil
}

type cachedTool struct {
	core.Tool
	cache *outputCache
}

func (t cachedTool) Run(ctx context.Context, b json.RawMessage) (string, error) {
	s, err := t.Tool.Run(ctx, b)
	if err != nil || len(s) <= 16<<10 {
		return s, err
	}
	c := t.cache
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.size+len(s) > 8<<20 {
		return s, nil
	}
	id := 0
	for i, v := range c.data {
		if v == s {
			id = i + 1
			break
		}
	}
	if id == 0 {
		if len(c.data) == 0 && c.registry.Register(c) != nil {
			return s, nil
		}
		c.data = append(c.data, s)
		id = len(c.data)
		c.size += len(s)
	}
	// A stable reference keeps repeated reads detectable by loopGuard.
	preview := fmt.Sprintf("%s\n[… вывод сокращён, %d байт. read_tool_output id=%d offset=4092 …]\n%s", strings.ToValidUTF8(s[:4096], ""), len(s), id, strings.ToValidUTF8(s[len(s)-2048:], ""))
	if len(c.events) < 100 {
		c.events = append(c.events, automation.Intervention{At: time.Now().UTC(), Rule: "offload", Message: "Сокращён вывод " + t.Name() + " · доступен по частям", Bytes: len(s) - len(preview)})
	}
	return preview, nil
}
func cacheOutputs(tools *core.ToolRegistry) (*outputCache, error) {
	c := &outputCache{registry: core.NewToolRegistry()}
	for _, name := range tools.Names() {
		t, _ := tools.Get(name)
		if err := c.registry.Register(cachedTool{t, c}); err != nil {
			return nil, err
		}
	}
	return c, nil
}
