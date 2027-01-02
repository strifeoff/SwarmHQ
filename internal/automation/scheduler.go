package automation

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"agentum/internal/core"
	"github.com/google/uuid"
)

func (c *Controller) loop() {
	tick := time.NewTicker(4 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-tick.C:
		case <-c.wake:
		}
		c.mu.Lock()
		work := false
		for _, j := range c.jobs {
			if j.State == "running" {
				work = true
				break
			}
		}
		now := time.Now().UTC()
		for _, s := range c.schedules {
			if due(s, now) {
				work = true
				break
			}
		}
		c.mu.Unlock()
		if !work {
			continue
		}
		catalog := c.runtime.Catalog(c.ctx)
		c.mu.Lock()
		if c.ctx.Err() == nil && c.fault == nil {
			c.fire(catalog, now)
			c.dispatch(catalog, now)
			c.supervise(catalog, time.Now().UTC())
		}
		c.mu.Unlock()
	}
}

type ready struct {
	job, id  string
	priority int
	created  time.Time
}

func (j Job) ready(t Task, now time.Time) bool {
	if t.State != "ready" || t.Help != "" || now.Before(t.Next) {
		return false
	}
	for _, d := range t.Depends {
		if x := j.task(d); x == nil || x.State != "done" {
			return false
		}
	}
	return true
}

func (t Task) allocations() int {
	n := 0
	for _, a := range t.Attempts[min(max(0, t.RetryFrom), len(t.Attempts)):] {
		if a.Agent == t.Agent && a.Reason != "clarification" {
			n++
		}
	}
	return n
}

func (c *Controller) capacity(j Job, a Agent, p Placement) string {
	if p.Status != "available" {
		return p.Status
	}
	var ram, vram, running, count int
	for _, l := range c.active {
		if blenderTools(j.Spec.MCP) && blenderTools(c.jobs[l.Job].Spec.MCP) && l.Task != monitorTask &&
			(!j.backgroundBlender() || !c.jobs[l.Job].backgroundBlender()) {
			return "blender_busy"
		}
		if l.Job == j.ID {
			running++
		}
		if l.Worker == p.Worker {
			count++
			ram += l.RAM
			vram += l.VRAM
		}
	}
	if running >= j.Spec.Parallel {
		return "parallel_limit"
	}
	if count+p.Busy >= p.Slots {
		return "worker_busy"
	}
	if a.RAM > 0 && (p.Resources == nil || ram+a.RAM > p.Resources.Free) {
		return "ram_unavailable"
	}
	if a.VRAM > 0 && (p.Resources == nil || vram+a.VRAM > p.Resources.VRAMFree) {
		return "vram_unavailable"
	}
	return ""
}

func (c *Controller) dispatch(cat Catalog, now time.Time) {
	var tasks []ready
	for _, j := range c.jobs {
		if j.State != "running" {
			continue
		}
		for _, t := range j.Tasks {
			if j.ready(t, now) {
				tasks = append(tasks, ready{j.ID, t.ID, t.Priority, j.Created})
			}
		}
	}
	sort.Slice(tasks, func(i, k int) bool {
		a, b := tasks[i], tasks[k]
		if a.priority != b.priority {
			return a.priority > b.priority
		}
		if !a.created.Equal(b.created) {
			return a.created.Before(b.created)
		}
		return a.id < b.id
	})
	for _, r := range tasks {
		if len(c.active) >= 8 || c.fault != nil {
			return
		}
		key := r.job + "/" + r.id
		if c.active[key] != nil || c.jobs[r.job].State != "running" {
			continue
		}
		j := clone(c.jobs[r.job])
		t := j.task(r.id)
		if t.Kind == "verify" {
			c.startVerification(key, j, t)
			continue
		}
		c.rebalance(&j, t, cat, now)
		if t.Kind == "peer" {
			c.replaceReviewer(&j, t, cat)
		}
		a := j.Team[t.Agent]
		p, ok := cat.find(a.Model)
		if t.Kind == "audit" && ok && p.Class == "local" && p.Binding == j.Bindings[t.Agent] && j.LocalAudit == t.Agent && c.reuseAudit(&j, t) {
			if c.save(&j, "audit.reused") != nil {
				return
			}
			continue
		}
		reason := ""
		switch {
		case t.Kind == "audit" && (p.Class != "local" || j.LocalAudit != a.ID):
			reason = "audit_skipped"
		case c.agents[a.ID].Disabled:
			reason = "agent_disabled"
		case !ok:
			reason = "offline"
		case p.Binding != j.Bindings[a.ID]:
			reason = "provider_changed"
		case routeAccess(j.Spec, a, p) != nil:
			reason = "permission_denied"
		case t.allocations() > a.Limits.Timing().Retries:
			reason = "retry_limit"
		case j.hybrid() && t.Kind == "work" && j.roleBusy(t.Agent):
			reason = "worker_busy"
		default:
			reason = c.capacity(j, a, p)
		}
		if reason != "" {
			if t.Kind == "audit" && reason != "worker_busy" && reason != "parallel_limit" {
				t.State = "done"
				t.Reason = "audit_skipped"
				if c.save(&j, "audit.skipped") != nil {
					return
				}
				continue
			}
			blocking := reason == "provider_changed" || reason == "retry_limit" || reason == "agent_disabled" || reason == "permission_denied" ||
				t.Kind == "peer" && (reason == "offline" || reason == "unavailable")
			if t.Reason == reason && !blocking {
				continue
			}
			t.Reason = reason
			if blocking {
				j.State = "blocked"
				j.Reason = reason
			}
			if c.save(&j, "task.blocked") != nil {
				return
			}
			continue
		}
		t.State = "running"
		t.Reason = ""
		attempt := Attempt{Profile: j.ruleProfile(p), ID: uuid.NewString(), Agent: t.Agent, Model: p.Ref, Worker: p.Worker, Start: time.Now().UTC(), Strategy: t.Strategy}
		attempt.FormatOnly = t.pendingFormat()
		attempt.Class = p.Class
		if j.hybrid() && a.Reasoning == "" {
			attempt.AutoEffort = true
			a.Reasoning = effortFor(*t, p)
		}
		if j.hybrid() || p.Class == "local" || p.Class == "lan" {
			attempt.Reasoning = a.Reasoning
			if attempt.Reasoning == "" {
				attempt.Reasoning = "auto"
			}
		}
		if t.Kind == "work" || t.Kind == "plan" || t.Kind == "repair" {
			j.Stacks = stackNames(candidateFiles(j))
			if len(j.Stacks) > 0 && !slices.Equal(j.Stacks, c.jobs[j.ID].Stacks) {
				j.notice(t.ID, "stack", "Определён стек · "+strings.Join(j.Stacks, ", "))
			}
		}
		if t.Kind == "review" || t.Kind == "peer" {
			j.notice(t.ID, "review", "Ревью в чистом контексте · только чтение")
		}
		t.Attempts = append(t.Attempts, attempt)
		if c.save(&j, "task.assigned") != nil {
			return
		}
		ctx, cancel := a.Limits.AttemptContext(c.ctx)
		lease := &lease{Live: Live{Job: j.ID, Task: t.ID, Worker: p.Worker, RAM: a.RAM, VRAM: a.VRAM}, attempt: attempt.ID, cancel: cancel}
		c.active[key] = lease
		ctx = core.WithThinkingBuffer(ctx, &lease.thinking)
		call := buildCall(j, *t, p, cat)
		if !attempt.FormatOnly {
			j.augment(&call, *t)
		}
		call.Agent.Reasoning = a.Reasoning
		call.AutoEffort = attempt.AutoEffort
		c.connectBoard(j, t, &call, key, lease)
		call.Resume = len(t.Attempts) > 1
		if len(call.MCP) > 0 && call.Resume {
			if prev := t.Attempts[len(t.Attempts)-2]; len(prev.Tools) > 0 {
				call.Prompt += "\nЖурнал вызовов до остановки (имена инструментов, факт успеха проверь отдельно): " + strings.Join(prev.Tools, ", ")
			}
			call.System += "\nЭтап возобновлён. До повторения операций проверь текущее состояние и уже созданные файлы. Сохрани результаты предыдущих исполнителей. Не повторяй завершённые действия."
		}
		if !attempt.FormatOnly && (t.Kind == "work" || t.Kind == "repair" || t.Kind == "plan" || t.Kind == "single") {
			if !j.Spec.Desktop || t.Agent == j.Spec.screenOwner() || t.Agent == j.Spec.Lead {
				call.RoleGrant = j.Spec.RoleGrant
				call.Desktop = j.Spec.Desktop && t.Agent == j.Spec.screenOwner() && t.Kind != "plan"
			}
		}
		c.configureBlender(&j, t, &call)
		c.configureClientWorkspace(j, *t, &call, attempt.FormatOnly)
		j.applyRules(&call, *t, attempt.FormatOnly)
		call.ToolDigest = func(digest string) {
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.active[key] != lease || ctx.Err() != nil {
				return
			}
			if lease.toolDigest != digest {
				lease.toolDigest = digest
				lease.toolRepeats = 0
			}
			lease.toolRepeats++
		}
		call.Tool = func(name string, running bool) {
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.active[key] == lease && ctx.Err() == nil {
				lease.toolChange(name, running)
			}
		}
		call.Progress = func(phase string, input, output int) {
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.active[key] == lease && ctx.Err() == nil {
				lease.Phase = phase
				lease.LastActivity = time.Now().UTC()
				lease.Input = input
				lease.Output = output
				lease.Generated = max(lease.Generated, output)
				lease.meter.add(lease.LastActivity, lease.Generated)
			}
		}
		c.wg.Go(func() {
			defer cancel()
			result, err := c.runtime.Execute(ctx, call, func(s string) {
				c.mu.Lock()
				defer c.mu.Unlock()
				if ctx.Err() == nil {
					lease.Text += s
					if len(lease.Text) > 32768 {
						lease.Text = lease.Text[len(lease.Text)-32768:]
					}
				}
			})
			if ctx.Err() != nil {
				err = context.Cause(ctx)
			}
			if call.ClientWorkspace != nil {
				result.staged, result.workerDir = call.ClientWorkspace.staged, call.ClientWorkspace.dir
			}
			c.finish(key, lease, p, result, err)
		})
	}
}
func (c *Controller) finish(key string, l *lease, p Placement, reply Reply, runErr error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active[key] != l {
		return
	}
	delete(c.active, key)
	defer c.signal()
	j := clone(c.jobs[l.Job])
	t := j.task(l.Task)
	if t == nil || t.State != "running" || len(t.Attempts) == 0 {
		return
	}
	last := &t.Attempts[len(t.Attempts)-1]
	if last.ID != l.attempt {
		return
	}
	last.WorkerDir = reply.workerDir
	if !last.FormatOnly {
		t.PendingWrites = reply.staged
	}
	last.End = time.Now().UTC()
	last.ThinkingIgnored = l.thinking.Snapshot().Ignored
	last.Input = reply.Input
	last.Output = reply.Output
	last.Tools = l.toolLog
	last.Rounds = reply.Rounds
	for _, e := range reply.Events {
		e.Task = t.ID
		e.Model = last.Model
		j.addNotice(e)
		last.Offloaded += e.Bytes
		last.Interventions++
	}
	last.Diagnostic = reply.Diagnostic
	if reply.EffortFallback {
		last.Reasoning = "auto"
		last.AutoEffort = false
		if last.Diagnostic == "" {
			last.Diagnostic = "Сервер отклонил автовыбор. Использован режим сервера."
		}
	}
	if seconds := last.End.Sub(last.Start).Seconds(); seconds > 0 {
		last.Speed = float64(last.Output) / seconds
	}
	last.Estimated = reply.Estimated
	last.Priced = p.InputPrice > 0 && p.OutputPrice > 0
	if last.Priced {
		last.Cost = (float64(reply.Input)*p.InputPrice + float64(reply.Output)*p.OutputPrice) / 1e6
	}
	event := "task.completed"
	if t.Kind == "audit" && c.ctx.Err() == nil && (runErr != nil || strings.TrimSpace(reply.Text) == "" || len(reply.Text) > MaxAnswerBytes) {
		t.State = "done"
		t.Reason = "audit_skipped"
		last.Reason = t.Reason
		_ = c.save(&j, "audit.skipped")
		return
	}
	if runErr == nil {
		runErr = validateAnswer(&j, t, strings.TrimSpace(reply.Text))
	}
	if runErr != nil {
		reason := "provider_error"
		switch {
		case errors.Is(runErr, core.ErrStepLimit):
			reason = "step_limit"
			last.Diagnostic = "Агент запросил дополнительный шаг после лимита обращений к модели."
		case errors.Is(runErr, core.ErrNoProgress):
			reason = "no_progress"
		case errors.Is(runErr, ErrBlender):
			reason = "blender_error"
		case errors.Is(runErr, ErrResponseSize):
			reason = "response_size"
			last.Diagnostic = "Достигнут защитный предел 2 МиБ на ответ. Сократите объём одного поручения."
		case errors.Is(runErr, ErrMCP):
			reason = "mcp_disconnected"
		case l.intervention != "" && errors.Is(runErr, context.Canceled):
			reason = "strategy_changed"
		case errors.Is(runErr, ErrAuth):
			reason = "provider_auth"
		case errors.Is(runErr, ErrModel):
			reason = "model_missing"
		case errors.Is(runErr, ErrContext):
			reason = "context_window"
		case errors.Is(runErr, invalid):
			reason = "invalid_output"
			if t.Kind != "single" {
				t.reject(strings.TrimSpace(reply.Text), runErr)
			}
		case errors.Is(runErr, denied):
			reason = "permission_denied"
		case errors.Is(runErr, core.ErrFirstToken):
			reason = "first_token_timeout"
		case errors.Is(runErr, core.ErrThinkingRejected):
			reason = "thinking_rejected"
		case errors.Is(runErr, core.ErrStreamIdle):
			reason = "stream_idle"
		case errors.Is(runErr, core.ErrRunTimeout):
			reason = "run_timeout"
		case errors.Is(runErr, context.DeadlineExceeded):
			reason = "timeout"
		case errors.Is(runErr, context.Canceled):
			reason = "interrupted"
		}
		if reason == "invalid_output" || reason == "no_progress" || reason == "response_size" || reason == "step_limit" {
			rule := reason
			if _, ok := runErr.(editMismatch); ok {
				rule = "edit_mismatch"
			}
			j.notice(t.ID, rule, map[string]string{"invalid_output": "Проверка формата отклонила ответ", "no_progress": "Повтор действий без прогресса", "edit_mismatch": "Запрошена точная замена по текущему содержимому", "response_size": "Ответ слишком велик", "step_limit": "Не хватило шагов"}[rule])
			last.Interventions++
		}
		last.Reason = reason
		if last.Diagnostic == "" && reason == "provider_error" {
			last.Diagnostic = fmt.Sprintf("Тип ошибки %T · обращений к модели %d", runErr, last.Rounds)
		}
		t.Reason = reason
		t.State = "failed"
		event = "task.failed"
		if c.ctx.Err() != nil {
			j.State = "paused"
			j.Reason = reason
			t.State = "interrupted"
		} else if t.allocations() <= j.Team[t.Agent].Limits.Timing().Retries &&
			(t.pendingFormat() || !last.FormatOnly && len(j.Spec.MCP) == 0 && j.Spec.RoleGrant == "" && ((t.allocations() == 1 && (reason == "no_progress" || reason == "response_size" || reason == "step_limit") && j.safeStrategyRetry(t, last)) || reason == "strategy_changed" || reason == "first_token_timeout" || reason == "stream_idle" || reason == "timeout" || reason == "run_timeout" ||
				p.Class == "local" && reason == "provider_error")) {
			if t.Kind == "work" && !t.pendingFormat() {
				t.Strategy = alternate(t.Strategy)
				if l.intervention != "" {
					t.Strategy = l.intervention
				}
			}
			t.State = "ready"
			t.Next = time.Now().Add(time.Duration(1<<min(t.allocations(), 5)) * time.Second)
			j.notice(t.ID, "retry", "Повтор · "+map[string]string{"compact": "компактный ответ", "by_file": "по файлам", "": "восстановление шага"}[t.Strategy])
			event = "task.retry_wait"
		} else {
			j.State = "blocked"
			j.Reason = reason
		}
		if !t.pendingFormat() {
			t.PendingWrites = nil
		}
	} else if j.State == "running" && j.Spec.Mode != Single {
		t.PendingWrites = nil
		if err := prepareReview(&j); err != nil {
			j.State = "needs_revision"
			j.Report = err.Error()
			j.Stage = "static_check"
			event = "verification.failed"
		}
	}
	if j.State == "completed" {
		event = "pipeline.completed"
	}
	if j.State == "waiting_plan" || j.State == "waiting_release" {
		event = "approval.required"
	}
	if j.State == "waiting_input" {
		event = "clarification.required"
	}
	if c.save(&j, event) == nil && j.State != "running" && c.ctx.Err() == nil {
		if n, ok := c.runtime.(interface{ Notice(string) }); ok {
			n.Notice(j.State)
		}
	}
}
