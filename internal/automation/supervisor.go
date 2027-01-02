package automation

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"agentum/internal/core"
	"agentum/internal/foundation"
)

// Count generated tokens only. Samples are cumulative totals, bucketed by
// second so a fast local model does not allocate per incoming fragment.
type rateMeter struct {
	first   time.Time
	samples []rateSample
}
type rateSample struct {
	at     time.Time
	tokens int
}

func (m *rateMeter) add(now time.Time, n int) {
	if n <= 0 {
		return
	}
	if m.first.IsZero() {
		m.first = now
	}
	if last := len(m.samples) - 1; last >= 0 {
		if m.samples[last].tokens >= n {
			return
		}
		if m.samples[last].at.Unix() == now.Unix() {
			m.samples[last].tokens = n
			return
		}
	}
	m.samples = append(m.samples, rateSample{now, n})
	if len(m.samples) > 12 {
		m.samples = m.samples[1:]
	}
}
func (m *rateMeter) rate(now time.Time) float64 {
	if len(m.samples) < 2 {
		return 0
	}
	end := m.samples[len(m.samples)-1]
	if now.Sub(end.at) > 10*time.Second {
		return 0
	}
	start := m.samples[0]
	for _, s := range m.samples {
		if now.Sub(s.at) >= 10*time.Second {
			start = s
		}
	}
	if d := now.Sub(start.at).Seconds(); d >= 1 {
		return float64(end.tokens-start.tokens) / d
	}
	return 0
}

const monitorTask = "@supervisor"

type Check struct {
	Class         string `json:",omitempty"`
	At            time.Time
	Summary       string
	Input, Output int
	Estimated     bool
}
type observation struct {
	ID, Phase, Risk                         string
	Attempt, ElapsedSec, IdleSec, Generated int
}
type decision struct {
	Actions []struct {
		Task     string `json:"task"`
		Strategy string `json:"strategy"`
	} `json:"actions"`
}

var strategies = map[string]string{
	"compact": "Смени подход. Сразу дай минимальное полное решение с кратким result. Удали повторы и лишние пояснения. Сохрани все требования, файлы и критерии приёмки.",
	"by_file": "Раздели работу внутри ответа по файлам или отдельным результатам. Закончи один фрагмент, затем переходи к следующему. Не дублируй уже написанное. Проверь полноту перед завершением JSON.",
}

func alternate(current string) string {
	if current == "compact" {
		return "by_file"
	}
	return "compact"
}

func observe(t Task, l *lease, now time.Time, interval time.Duration) observation {
	a := t.Attempts[len(t.Attempts)-1]
	at := l.LastActivity
	if at.IsZero() {
		at = a.Start
	}
	elapsed := now.Sub(a.Start)
	idle := now.Sub(at)
	o := observation{ID: t.ID, Phase: l.Phase, Attempt: len(t.Attempts), ElapsedSec: int(elapsed.Seconds()), IdleSec: int(idle.Seconds()), Generated: l.Generated}
	switch {
	case len(l.Tools) > 0:
		o.Phase = "tool"
		if idle >= interval {
			o.Risk = "stalled"
		}
	case l.toolRepeats >= 3 || core.RepeatedTail(l.Text) || l.Phase == "thinking" && l.thinking.Snapshot().Loop:
		o.Risk = "loop"
	case idle >= interval:
		o.Risk = "stalled"
	case l.Phase == "thinking" && len(l.Text) == 0 && elapsed >= 2*interval:
		o.Risk = "long_thinking"
	}
	return o
}

// The lead sees only counters and IDs. A check cannot issue commands,
// change recipients, widen the task or override the retry budget.
func (c *Controller) supervise(cat Catalog, now time.Time) {
	for id, j := range c.jobs {
		if j.State != "running" || j.Spec.Mode == Single || len(j.Spec.ChatRoles) == 0 {
			continue
		}
		lead := j.Team[j.Spec.Lead]
		interval := j.interval()
		key := id + "/" + monitorTask
		if interval <= 0 || c.active[key] != nil {
			continue
		}
		var start time.Time
		var observations []observation
		attempts := map[string]string{}
		for _, t := range j.Tasks {
			if t.Kind != "work" || t.State != "running" || len(t.Attempts) == 0 {
				continue
			}
			l := c.active[id+"/"+t.ID]
			if l == nil || l.intervention != "" {
				continue
			}
			// A retry must not postpone observation indefinitely.
			since := t.Attempts[min(t.RetryFrom, len(t.Attempts)-1)].Start
			if start.IsZero() || since.Before(start) {
				start = since
			}
			observations = append(observations, observe(t, l, now, interval))
			attempts[t.ID] = l.attempt
		}
		if len(observations) == 0 {
			continue
		}
		if n := len(j.Checks); n > 0 && j.Checks[n-1].At.After(start) {
			start = j.Checks[n-1].At
		}
		if now.Sub(start) < interval {
			continue
		}
		if j.Optimization != nil && j.Optimization.Monitor && !slices.ContainsFunc(observations, func(o observation) bool { return o.Risk != "" }) {
			c.applyCheck(id, now, interval, attempts, decision{}, Reply{}, false)
			continue
		}
		p, ok := cat.find(lead.Model)
		eligible := ok && len(c.active) < 8 && p.Binding == j.Bindings[j.Spec.Lead] && routeAccess(j.Spec, lead, p) == nil
		// The supervisory call uses a model slot, not a work assignment.
		checkJob := j
		checkJob.Spec.Parallel++
		if !eligible || c.capacity(checkJob, lead, p) != "" {
			c.applyCheck(id, now, interval, attempts, decision{}, Reply{}, false)
			continue
		}
		ctx, cancel := context.WithTimeout(c.ctx, min(time.Minute, interval))
		lease := &lease{Live: Live{Job: id, Task: monitorTask, Worker: p.Worker, RAM: lead.RAM, VRAM: lead.VRAM}, cancel: cancel}
		c.active[key] = lease
		lead = stageAgent(lead)
		call := Call{Agent: lead, Placement: p, Prompt: payload(observations), System: `Контроль выполнения. Ты проверяешь телеметрию исполнителей. Верни только JSON {"actions":[{"task":"ID","strategy":"compact"}]}. Пустой actions означает продолжить. Включай только этапы с Risk loop (повтор текста), stalled (длительный простой) или long_thinking (долгая обработка без видимого результата). Для повтора выбери by_file, для простоя — compact. При активной полезной генерации оставь задачу в работе. Не запрашивай инструменты.`}
		c.wg.Go(func() {
			defer cancel()
			result, err := c.runtime.Execute(ctx, call, func(string) {})
			var d decision
			valid := err == nil && len(result.Text) <= 4096 && foundation.DecodeStrict([]byte(unwrapObject(result.Text)), &d) == nil && len(d.Actions) <= maxTasks
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.active[key] != lease {
				return
			}
			delete(c.active, key)
			if c.ctx.Err() != nil || c.fault != nil {
				return
			}
			if !valid {
				d = decision{}
			}
			c.applyCheck(id, time.Now().UTC(), interval, attempts, d, result, valid)
		})
	}
}

func (c *Controller) applyCheck(id string, now time.Time, interval time.Duration, attempts map[string]string, d decision, result Reply, valid bool) {
	j := clone(c.jobs[id])
	if j.State != "running" {
		return
	}
	source := "Координатор"
	if valid {
		source = "Прораб"
	}
	var lines []string
	var cancel []*lease
	for _, t := range j.Tasks {
		l := c.active[id+"/"+t.ID]
		if l == nil || t.State != "running" || l.attempt != attempts[t.ID] || l.intervention != "" {
			continue
		}
		o := observe(t, l, now, interval)
		note := "в работе"
		strategy := ""
		if o.Risk != "" {
			note = map[string]string{"loop": "повтор вывода", "stalled": "простой", "long_thinking": "долгая обработка"}[o.Risk]
			for _, a := range d.Actions {
				if a.Task == t.ID && strategies[a.Strategy] != "" {
					strategy = a.Strategy
				}
			}
			if strategy == "" && (o.Risk == "loop" || o.Risk == "stalled") {
				strategy = alternate(t.Strategy)
			}
			if strategy != "" && len(j.Spec.MCP) == 0 && j.Spec.RoleGrant == "" && t.allocations() <= j.Team[t.Agent].Limits.Timing().Retries {
				if strategy == t.Strategy {
					strategy = alternate(strategy)
				}
				l.intervention = strategy
				cancel = append(cancel, l)
				if strategy == "compact" {
					note += " → краткое решение"
				} else {
					note += " → по частям"
				}
			} else {
				note += " · без перезапуска"
			}
			j.notice(t.ID, "supervisor", source+" · "+note)
		}
		lines = append(lines, fmt.Sprintf("%s · %s — %s", j.Team[t.Agent].Name, t.ID, note))
	}
	if len(lines) == 0 {
		return
	}
	j.Checks = append(j.Checks, Check{At: now, Class: j.Classes[j.Spec.Lead], Summary: source + " · " + strings.Join(lines, " / "), Input: result.Input, Output: result.Output, Estimated: result.Estimated})
	if c.save(&j, "supervisor.checked") == nil {
		for _, l := range cancel {
			l.cancel()
		}
	}
}

func (l *lease) toolChange(name string, running bool) {
	l.LastActivity = time.Now().UTC()
	if running {
		l.Phase = "tool"
		l.Tools = append(l.Tools, name)
		if len(l.toolLog) < 32 {
			l.toolLog = append(l.toolLog, name)
		}
	} else if i := slices.Index(l.Tools, name); i >= 0 {
		l.Tools = slices.Delete(l.Tools, i, i+1)
	}
}
