package orchestr

import (
	"fmt"

	"agentum/internal/agentlog"
	"agentum/internal/core"
)

type Counters struct {
	ContextUsed   int    `json:"contextUsed"`
	ContextLimit  int    `json:"contextLimit"`
	ContextSource string `json:"contextSource"`
	ContextModel  string `json:"contextModel,omitempty"`
	Compressed    bool   `json:"compressed"`
	TaskSpent     int    `json:"taskSpent"`
}

func (s *Slot) Limits() *core.RoleLimits {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.limits == nil {
		return nil
	}
	out := *s.limits
	return &out
}

// A health check may already have discovered the window. Never make an
// outgoing request from the role status endpoint.
func (s *Slot) window(ref string, l core.RoleLimits) (int, string) {
	if !l.AutoContext {
		return l.ContextSize, "manual"
	}
	p, id, err := s.proj.provider.Resolve(ref)
	if err == nil {
		if catalog, ok := p.(interface{ ContextSize(string) int }); ok {
			if n := catalog.ContextSize(id); n > 0 {
				return n, "server"
			}
		}
	}
	return l.ContextSize, "fallback"
}

func (s *Slot) Counters() Counters {
	s.mu.Lock()
	c, model := s.counters, s.model
	if s.current != nil && s.current.Model != "" {
		model = s.current.Model
	}
	s.mu.Unlock()
	if c.ContextModel == "" {
		c.ContextModel = model
	}
	if l := s.Limits(); l != nil {
		c.ContextLimit, c.ContextSource = s.window(c.ContextModel, *l)
	}
	return c
}

func (s *Slot) checkBudget() error {
	spent, limit := s.Spent(), s.Budget()
	which := "сессии"
	if l := s.Limits(); l != nil && !l.Unlimited && l.TaskTokens > 0 {
		s.mu.Lock()
		n := s.counters.TaskSpent
		s.mu.Unlock()
		if n >= l.TaskTokens {
			spent, limit, which = n, l.TaskTokens, "задачи"
		}
	}
	if limit == 0 || spent < limit {
		return nil
	}
	s.journal.Record(s.role, agentlog.KindBudgetExceeded, map[string]string{"spent": fmt.Sprint(spent), "budget": fmt.Sprint(limit), "scope": which})
	return fmt.Errorf("%w: %s, лимит %s, потрачено %d из %d токенов", ErrBudgetExceeded, s.role, which, spent, limit)
}

func (s *Slot) prepareContext(target string, messages []core.Message, tools []core.ToolSpec) ([]core.Message, error) {
	l := s.Limits()
	if l == nil {
		return messages, nil
	}
	size, source := s.window(target, *l)
	out, count, compressed, err := core.ContextWindow(messages, tools, *l, size)
	s.mu.Lock()
	s.counters.ContextUsed = count
	s.counters.ContextLimit = size
	s.counters.ContextSource = source
	s.counters.ContextModel = target
	s.counters.Compressed = compressed
	s.mu.Unlock()
	return out, err
}
