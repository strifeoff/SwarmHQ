package automation

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"agentum/internal/core"
	"agentum/internal/devloop"
	"agentum/internal/foundation"

	"github.com/google/uuid"
)

type lease struct {
	toolDigest  string
	toolRepeats int
	Live
	thinking     core.ThinkingBuffer
	meter        rateMeter
	toolLog      []string
	intervention string
	cancel       context.CancelFunc
	attempt      string
}
type receipt struct{ Hash, Result string }
type Controller struct {
	library    map[string]Entry
	previews   map[string]*devloop.Preview
	copyMu     sync.Mutex
	lastCopies map[string]string
	options    Optimization
	mu         sync.Mutex
	db         *foundation.Engine
	root       string
	runtime    Runtime
	ctx        context.Context
	stop       context.CancelFunc
	wg         sync.WaitGroup
	wake       chan struct{}
	jobs       map[string]Job
	agents     map[string]Agent
	schedules  map[string]Schedule
	seen       map[string]receipt
	active     map[string]*lease
	fault      error
}

func restore[T any](db *foundation.Engine, kind string, dst map[string]T) error {
	rows, err := db.Records(kind)
	if err != nil {
		return err
	}
	for _, r := range rows {
		var v T
		if err = json.Unmarshal(r.Body, &v); err != nil {
			return err
		}
		dst[r.ID] = v
	}
	return nil
}
func Open(db *foundation.Engine, dir string, rt Runtime) (*Controller, error) {
	ctx, stop := context.WithCancel(context.Background())
	c := &Controller{library: map[string]Entry{}, db: db, root: dir, runtime: rt, ctx: ctx, stop: stop, wake: make(chan struct{}, 1), jobs: map[string]Job{}, agents: map[string]Agent{}, schedules: map[string]Schedule{}, seen: map[string]receipt{}, active: map[string]*lease{}}
	for _, err := range []error{restore(db, "library", c.library), restore(db, "agent", c.agents), restore(db, "job", c.jobs), restore(db, "operator", c.schedules), restore(db, "receipt", c.seen)} {
		if err != nil {
			stop()
			return nil, err
		}
	}
	saved := map[string]Optimization{}
	if err := restore(db, "optimization", saved); err != nil {
		stop()
		return nil, err
	}
	c.options = preset("balanced")
	if opt, ok := saved["project"]; ok {
		c.options = opt
	}
	for _, j := range c.jobs {
		// Repair the in-memory timeline of old, already accepted runs only.
		j.restoreReviewTimeline()
		if j.State != "running" {
			continue
		}
		crash := false
		for i := range j.Tasks {
			t := &j.Tasks[i]
			if t.State != "running" {
				continue
			}
			t.State = "interrupted"
			t.Reason = "Выполнение прервано. Проверьте расход перед повтором."
			if n := len(t.Attempts); n > 0 {
				t.Attempts[n-1].End = time.Now().UTC()
				t.Attempts[n-1].Reason = "interrupted"
			}
			crash = true
		}
		if crash || j.Spec.External || j.Development != nil {
			j.State = "paused"
			j.Reason = "Запуск восстановлен. Требуется продолжение."
			if err := c.save(&j, "pipeline.recovered"); err != nil {
				stop()
				return nil, err
			}
		}
	}
	c.wg.Go(c.loop)
	return c, nil
}
func (c *Controller) Close() {
	c.stop()
	c.wg.Wait()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, j := range c.jobs {
		c.revokeScreen(j)
	}
	for id, preview := range c.previews {
		preview.Close()
		delete(c.previews, id)
	}
}
func (c *Controller) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}
func (c *Controller) StopDesktop(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.revokeScreen(c.jobs[id])
}
func (c *Controller) DesktopGrant(id string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if j, ok := c.jobs[id]; ok && j.Spec.Desktop {
		return j.Spec.RoleGrant
	}
	return ""
}
func (c *Controller) revokeScreen(j Job) {
	if j.Spec.Desktop {
		if r, ok := c.runtime.(interface{ StopDesktop(string) }); ok {
			r.StopDesktop(j.Spec.RoleGrant)
		}
	}
}
func (c *Controller) save(j *Job, kind string) error {
	j.Updated = time.Now().UTC()
	j.Version++
	batch := []foundation.Record{record("job", j.ID, j.Version, *j)}
	proposal := c.suggestion(*j)
	if j.RolledBack {
		if e := c.library["learn-"+j.ID]; e.State == "approved" {
			e.State = "pending"
			e.Version++
			e.Updated = j.Updated
			proposal = &e
		}
	}
	if proposal != nil {
		batch = append(batch, record("library", proposal.ID, proposal.Version, *proposal))
	}
	err := c.db.Commit(batch, foundation.Event{Type: kind, Actor: "scheduler", RunID: j.ID, Revision: j.Version})
	if err != nil {
		c.fault = err
		return err
	}
	if proposal != nil {
		c.library[proposal.ID] = *proposal
	}
	c.jobs[j.ID] = *j
	if j.terminal() || j.State == "waiting_release" || j.State == "paused" || j.State == "blocked" {
		c.revokeScreen(*j)
	}
	if j.AutoApply && !j.Applied && j.State == "waiting_release" && j.ApplyError == "" {
		if e := c.writePatch(j, false); e != nil {
			j.ApplyError = "Исходники изменились или запись недоступна. Сверьте изменения и права доступа."
		}
		return c.save(j, "workspace.checked")
	}
	c.signal()
	return nil
}

func (c *Controller) View(ctx context.Context, withCatalog bool) (View, error) {
	v := View{Project: c.db.ProjectID()}
	if withCatalog {
		v.Catalog = c.runtime.Catalog(ctx)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fault != nil {
		return v, c.fault
	}
	v.Optimization = c.options
	if withCatalog {
		v.Presets = map[string]Optimization{"balanced": preset("balanced"), "economy": preset("economy"), "quality": preset("quality")}
	}
	for _, a := range c.agents {
		v.Agents = append(v.Agents, a)
	}
	sort.Slice(v.Agents, func(i, j int) bool { return v.Agents[i].Name < v.Agents[j].Name })
	for _, s := range c.schedules {
		v.Schedules = append(v.Schedules, s)
	}
	for _, a := range c.active {
		item := a.Live
		item.Tools = slices.Clone(item.Tools)
		item.Speed = a.meter.rate(time.Now())
		v.Active = append(v.Active, item)
	}
	for _, j := range c.jobs {
		// Large inputs and generated files are fetched only on explicit inspection.
		if j.Spec.Direct != nil && j.State == "completed" && j.Decision != nil && j.Decision.Action != "reply" && j.Decision.Action != "request_permission" {
			continue
		}
		j.Focus = ""
		j.Decision = nil
		j.Resources = nil
		j.Sources = nil
		j.Development = nil
		j.Memory = nil
		j.PriorReview = nil
		j.Knowledge = nil
		j.Messages = nil
		j.History = nil
		j.Team = nil
		j.Bindings = nil
		j.Spec.Images = nil
		j.Spec.AttachmentText = ""
		j.Tasks = slices.Clone(j.Tasks)
		for i := range j.Tasks {
			t := &j.Tasks[i]
			t.Changes = nil
			t.PendingWrites = nil
			t.Attempts = slices.Clone(t.Attempts)
			for k := range t.Attempts {
				t.Attempts[k].Rejected = ""
			}
			t.Result = ""
			t.Prompt = ""
		}
		j.Summary = ""
		j.Report = ""
		v.Jobs = append(v.Jobs, j)
	}
	sort.Slice(v.Jobs, func(i, j int) bool { return v.Jobs[i].Updated.After(v.Jobs[j].Updated) })
	return v, nil
}
func (c *Controller) Get(id string) (Job, error) {
	return c.get(id, false)
}

func (c *Controller) ChatView(id string) (Job, error) {
	return c.get(id, true)
}

func (c *Controller) get(id string, chat bool) (Job, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	j, ok := c.jobs[id]
	if !ok {
		return Job{}, missing
	}
	out := clone(j)
	out.Decision.normalizePermission()
	out.Resources = nil
	if chat && !j.RolledBack {
		out.SkillPending = c.library["learn-"+id].State == "pending"
	}
	if chat && c.developmentAllowed() {
		out.BlenderPath = c.blenderWork(j)
	}
	out.Usage = out.usage()
	if out.Memory != nil {
		out.Memory.Base = nil
	}
	if chat && exportable(j) {
		out.ExportFiles = exportNames(candidateFiles(j))
		if trial, dir := j.webBuild(); dir != "" {
			out.WebBuild = filepath.Join(trial.Directory, dir)
			if p := c.previews[id]; p != nil {
				out.PreviewURL = p.URL
			}
		}
	}
	for _, l := range c.active {
		if l.Job == id && (l.Task == monitorTask || out.task(l.Task) != nil && out.task(l.Task).State == "running") {
			v := l.Live
			if chat {
				v.Thinking = l.thinking.Snapshot()
			}
			v.Tools = slices.Clone(l.Tools)
			v.Speed = l.meter.rate(time.Now())
			out.Live = append(out.Live, v)
		}
	}
	return out, nil
}
func (c *Controller) Archive(id string) ([]byte, error) {
	j, err := c.Get(id)
	if err != nil {
		return nil, err
	}
	return archiveJob(j)
}

func (c *Controller) create(spec Spec, cat Catalog, id string) (Job, error) {
	team := map[string]Agent{}
	if len(spec.ChatRoles) > 0 {
		if len(spec.ChatRoles) > 12 || len(spec.Team) > 0 || spec.Lead != "" {
			return Job{}, invalid
		}
		for i, name := range spec.ChatRoles {
			at := slices.IndexFunc(cat.Roles, func(a Agent) bool { return a.Name == name })
			if at < 0 {
				return Job{}, (Agent{Name: name}).problem(unavailable, "роль отсутствует в команде чата")
			}
			a := cat.Roles[at]
			a.ID = fmt.Sprintf("chat-%d", i)
			team[a.ID] = a
			spec.Team = append(spec.Team, a.ID)
		}
		spec.Lead = spec.Team[0]
		if spec.Mode == Developer && spec.Pipeline == "" {
			spec.Pipeline = "initial"
		}
	} else {
		if len(spec.Team) > 12 || len(spec.Images) > 3 {
			return Job{}, invalid
		}
		for _, aid := range spec.Team {
			if _, dup := team[aid]; dup {
				return Job{}, invalid
			}
			a, ok := c.agents[aid]
			if !ok {
				return Job{}, (Agent{Name: aid}).problem(denied, "агент не найден. Обновите команду")
			}
			if a.Disabled {
				return Job{}, a.problem(denied, "агент отключён")
			}
			team[aid] = a
		}
	}
	j, err := makeJob(spec, team, cat, c.root, id)
	if err != nil {
		return Job{}, err
	}
	if err := c.bindLibrary(&j); err != nil {
		return Job{}, err
	}
	if spec.Parent != "" {
		prev, ok := c.jobs[spec.Parent]
		if !ok || prev.Spec.Mode != Single || prev.State != "completed" || prev.Spec.Lead != spec.Lead || prev.Bindings[spec.Lead] != j.Bindings[spec.Lead] {
			return Job{}, denied
		}
		j.History = append(slices.Clone(prev.History), Turn{"user", prev.Spec.Goal}, Turn{"assistant", prev.Report})
		for len(j.History) > 24 || len(payload(j.History)) > 64000 {
			j.History = j.History[2:]
		}
	}
	if spec.UseBoard {
		var cursor int64
		for {
			facts, err := c.db.Board(cursor)
			if err != nil {
				return Job{}, err
			}
			for _, f := range facts {
				j.Knowledge = append(j.Knowledge, f.Section+" · "+f.Fact)
				cursor = f.Revision
			}
			if len(facts) < 100 {
				break
			}
		}
		if len(j.Knowledge) > 20 {
			j.Knowledge = j.Knowledge[len(j.Knowledge)-20:]
		}
	}
	j.configure(c.options, cat)
	if err := c.initDirection(&j); err != nil {
		return Job{}, err
	}
	if err := c.linkDirection(&j); err != nil {
		return Job{}, err
	}
	j.Version = 1
	return j, nil
}

// Read the live roles only on a user action for this job. Background
// retries must not pick up a different dialog's identically named role.
func (j *Job) syncReasoning(cat Catalog, name string) bool {
	if len(j.Spec.ChatRoles) == 0 {
		return false
	}
	matched := false
	for id, agent := range j.Team {
		if name != "" && name != agent.Name {
			continue
		}
		p, ok := cat.find(agent.Model)
		if !ok || (p.Class != "local" && p.Class != "lan") || p.Binding == "" || p.Binding != j.Bindings[id] {
			continue
		}
		for _, role := range cat.Roles {
			if role.Name == agent.Name && role.Model == agent.Model && core.ValidReasoning(role.Reasoning) {
				agent.Reasoning = role.Reasoning
				j.Team[id] = agent
				matched = true
				break
			}
		}
	}
	return matched
}

func (c *Controller) Command(ctx context.Context, r Request) (string, error) {
	if !meshKey(r.Key) {
		return "", invalid
	}
	fingerprint := checksum([]byte(payload(r)))
	var cat Catalog
	switch r.Action {
	case "agent", "start", "schedule", "trigger", "edit", "allow_desktop":
		cat = c.runtime.Catalog(ctx)
	case "resume", "answer", "approve", "sync_reasoning", "develop":
		if local, ok := c.runtime.(interface{ LocalCatalog(context.Context) Catalog }); ok && !(r.Action == "develop" && r.ClientTools) {
			cat = local.LocalCatalog(ctx)
		} else {
			cat = c.runtime.Catalog(ctx)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fault != nil {
		return "", c.fault
	}
	if prev, ok := c.seen[r.Key]; ok {
		if prev.Hash != fingerprint {
			return "", conflict
		}
		return prev.Result, nil
	}
	if (r.Action == "schedule" || r.Action == "edit") && r.Spec.Mode == Single && len(r.Targets) == 0 {
		return "", denied
	}
	if r.Targets != nil && (r.Action == "start" || r.Action == "schedule" || r.Action == "edit") {
		for _, name := range r.Spec.ChatRoles {
			at := slices.IndexFunc(cat.Roles, func(a Agent) bool { return a.Name == name })
			if at >= 0 {
				a := cat.Roles[at]
				if model, ok := cat.find(a.Model); ok && r.Targets[name] != model.Binding {
					return "", a.problem(conflict, "маршрут роли изменился. Проверьте получателей и повторите отправку")
				}
			}
		}
		for _, aid := range r.Spec.Team {
			a, ok := c.agents[aid]
			if !ok {
				continue
			}
			if model, found := cat.find(a.Model); found && model.Binding != r.Targets[aid] {
				return "", a.problem(conflict, "модель или адрес изменились. Обновите список и проверьте получателей")
			}
		}
	}
	id := r.ID
	if id == "" {
		id = uuid.NewString()
	}
	var batch []foundation.Record
	var j Job
	var a Agent
	var op Schedule
	var err error
	var version int64
	var updated *Optimization
	switch r.Action {
	case "optimize":
		if r.Optimization == nil || r.ID != "" {
			return "", invalid
		}
		if c.options.Version != r.Version {
			return "", conflict
		}
		opts, e := r.Optimization.normalized()
		if e != nil {
			return "", e
		}
		opts.Version = r.Version + 1
		updated = &opts
		version = opts.Version
		id = "project"
		batch = append(batch, record("optimization", id, version, opts))
	case "agent":
		a = r.Agent
		if !core.ValidReasoning(a.Reasoning) {
			return "", invalid
		}
		prev := c.agents[id]
		if prev.Version != r.Version || r.ID != "" && prev.ID == "" {
			return "", conflict
		}
		if a.Limits != nil && a.Limits.Validate() != nil || strings.TrimSpace(a.Name) == "" || strings.TrimSpace(a.Role) == "" || len(a.Name) > 120 || len(a.Role) > 240 || len(a.Instructions) > 8192 || a.RAM < 0 || a.RAM > 1<<24 || a.VRAM < 0 || a.VRAM > 1<<22 {
			return "", invalid
		}
		if _, ok := cat.find(a.Model); !ok && !a.Disabled {
			return "", a.problem(unavailable, "модель недоступна. Проверьте провайдера или подключение узла")
		}
		a.ID = id
		a.Version = prev.Version + 1
		version = a.Version
		batch = append(batch, record("agent", id, a.Version, a), record("agent_history", fmt.Sprintf("%s.%d", id, a.Version), 1, a))
	case "start":
		if r.ID != "" || r.Spec.Trigger != "" && r.Spec.Trigger != "once" {
			return "", invalid
		}
		j, err = c.create(r.Spec, cat, id)
	case "allow_desktop", "deny_desktop":
		prev, ok := c.jobs[id]
		if !ok {
			return "", missing
		}
		j = clone(prev)
		err = j.decideDesktop(r, cat)
	case "publish":
		prev, ok := c.jobs[id]
		if !ok || prev.Version != r.Version || prev.State != "completed" || prev.Published {
			return "", conflict
		}
		j = clone(prev)
		j.Version++
		j.Published = true
		j.Updated = time.Now().UTC()
	case "schedule", "edit", "pause_operator", "resume_operator", "stop_operator", "trigger":
		op, j, err = c.operatorCommand(id, r, cat)
		if j.ID != "" {
			id = j.ID
		}
	default:
		existing, ok := c.jobs[id]
		if !ok {
			return "", missing
		}
		if existing.Version != r.Version || existing.terminal() {
			return "", conflict
		}
		if r.Action == "develop" && r.ClientTools {
			for _, agent := range existing.Team {
				if placement, found := cat.find(agent.Model); found && placement.IsDeveloperClient() {
					if !placement.Tools {
						return "", agent.problem(denied, "включите «Вызовы функций» у модели ChatGPT или Claude Code на узле")
					}
				}
			}
		}
		j = clone(existing)
		if r.Action == "develop" || r.Action == "resume" || r.Action == "approve" && j.State == "waiting_plan" {
			j.configure(c.options, cat)
		}
		if r.Action == "sync_reasoning" {
			if j.State != "running" || r.Value == "" || !j.syncReasoning(cat, r.Value) {
				return "", conflict
			}
		} else {
			err = c.control(&j, r)
			if err == nil && j.State == "running" && (r.Action == "resume" || r.Action == "answer" || r.Action == "approve" || r.Action == "develop") {
				j.syncReasoning(cat, "")
				if r.Action == "resume" && j.Stage == "review" && j.Optimization != nil {
					if review := j.task("review"); review != nil && review.State == "ready" {
						if j.Memory == nil {
							j.indexProject(nil)
						}
						if !j.hybrid() && len(review.Depends) > 0 && !strings.HasPrefix(review.Depends[0], "@audit-") {
							next := *review
							j.Tasks = j.Tasks[:len(j.Tasks)-1]
							j.addAudit(&next)
							j.Tasks = append(j.Tasks, next)
						}
					}
				}
			}
		}
		if err == nil && (r.Action == "resume" || r.Action == "develop") && j.Spec.Mode != Single {
			if checkErr := prepareReview(&j); checkErr != nil {
				j.State = "needs_revision"
				j.Report = checkErr.Error()
				j.Stage = "static_check"
			}
		}
		j.Version++
		j.Updated = time.Now().UTC()
	}
	if err != nil {
		return "", err
	}
	if op.ID != "" {
		version = op.Version
		batch = append(batch, record("operator", op.ID, op.Version, op))
	}
	var proposal *Entry
	if j.ID != "" {
		proposal = c.suggestion(j)
		if proposal != nil {
			batch = append(batch, record("library", proposal.ID, proposal.Version, *proposal))
		}
		version = j.Version
		batch = append(batch, record("job", id, j.Version, j))
	}
	ack := receipt{fingerprint, id}
	batch = append(batch, record("receipt", r.Key, 1, ack))
	event := foundation.Event{Type: "automation." + r.Action, Actor: "user", RunID: id, Revision: version}
	if r.Action == "publish" {
		err = c.db.CommitQuote(batch, event, j.Report, r.Task, r.Value)
	} else {
		err = c.db.Commit(batch, event)
	}
	if err != nil {
		return "", err
	}
	if proposal != nil {
		c.library[proposal.ID] = *proposal
	}
	c.seen[r.Key] = ack
	if updated != nil {
		c.options = *updated
	}
	if a.ID != "" {
		c.agents[id] = a
	}
	if op.ID != "" {
		c.schedules[op.ID] = op
	}
	if j.ID != "" {
		c.jobs[id] = j
		if j.terminal() || j.State == "paused" {
			c.revokeScreen(j)
		}
		if r.Action == "amend" || r.Action == "hold_step" || r.Action == "direct_apply" {
			for _, l := range c.active {
				if l.Job == id {
					if t := j.task(l.Task); t == nil || t.State != "running" {
						l.cancel()
					}
				}
			}
		}
		if j.State == "cancelled" || j.State == "paused" {
			for _, l := range c.active {
				if l.Job == id {
					l.cancel()
				}
			}
		}
	}
	if a.Disabled {
		for _, l := range c.active {
			if job := c.jobs[l.Job]; l.Task == monitorTask && job.Spec.Lead == id || job.task(l.Task) != nil && job.task(l.Task).Agent == id {
				l.cancel()
			}
		}
	}
	c.signal()
	return id, nil
}

func meshKey(k string) bool {
	if len(k) < 8 || len(k) > 100 {
		return false
	}
	for _, x := range k {
		if x > 127 || x < 33 {
			return false
		}
	}
	return true
}

func (c *Controller) control(j *Job, r Request) error {
	if r.Blender && j.Development != nil && j.Development.Sandbox {
		return denied
	}
	if r.Blender && ((r.Action != "resume" && r.Action != "develop") || c.blenderWork(*j) == "" || !c.developmentAllowed()) {
		return denied
	}
	if len(r.Spec.MCP) > 0 && (r.Action == "resume" || r.Action == "develop") {
		if len(r.Spec.MCP) != len(j.Spec.MCP) {
			return denied
		}
		for name := range j.Spec.MCP {
			if r.Spec.MCP[name] == "" {
				return denied
			}
		}
		j.Spec.MCP = r.Spec.MCP
	}
	if r.Reviewer != "" {
		if (r.Action != "resume" && r.Action != "develop") || !j.canRetryReview() {
			return conflict
		}
		if a, ok := j.Team[r.Reviewer]; !ok || a.Disabled || !slices.Contains(j.Spec.Team, r.Reviewer) {
			return denied
		}
	}
	switch r.Action {
	case "direct_apply":
		return c.applyDirective(j, r.Value)
	case "amend":
		return amend(j, r)
	case "hold_step", "resume_step", "remove_step":
		if j.coordinating() {
			return conflict
		}
		return editStep(j, r)
	case "develop":
		if r.Sandbox && (r.ClientTools || r.Blender || j.Spec.Desktop || j.Spec.RoleGrant != "" || len(j.Spec.MCP) > 0) {
			return denied
		}
		if j.Development != nil && j.Development.Sandbox != r.Sandbox {
			return conflict
		}
		j.AutoApply = r.AutoApply && j.Spec.Pipeline == "maintenance" && !j.Spec.RunOnly && !r.Blender
		j.ApplyError = ""
		if !c.developmentAllowed() || r.Value != "allow-local-execution" || j.Spec.Mode != Developer || j.Spec.Pipeline == "onboarding" || len(j.Spec.ChatRoles) == 0 {
			return denied
		}
		if j.State != "waiting_plan" && j.State != "needs_revision" && j.State != "waiting_release" && !j.canRetryReview() {
			return conflict
		}
		if !sourceMatches(c.root, *j) {
			return foundation.ErrSource
		}
		if j.State != "waiting_plan" {
			if len(changes(*j)) == 0 {
				return conflict
			}
			if j.canRetryReview() {
				t := j.task("review")
				j.PriorReview = t.Attempts
				j.Reviewer = t.Agent
				if r.Reviewer != "" {
					j.Reviewer = r.Reviewer
				}
				if j.Development != nil {
					// Keep the evidence of previous local runs and corrections.
					deps := t.Depends
					j.Tasks = j.Tasks[:len(j.Tasks)-1]
					appendVerification(j, deps)
					j.State, j.Reason, j.Report = "running", "", ""
					return nil
				}
			}
			// A previous static review cannot substitute for a real run.
			trimVerification(j)
		}
		j.Development = &Development{Sandbox: r.Sandbox, SandboxNetwork: r.Sandbox && r.SandboxNetwork, Blender: r.Blender, ClientTools: r.ClientTools && !r.Blender && j.State == "waiting_plan"}
		j.State = "running"
		j.Stage = "development"
		j.Reason = ""
		j.Report = ""
	case "cancel", "pause":
		if r.Action == "pause" && j.State != "running" {
			return conflict
		}
		j.State = "cancelled"
		if r.Action == "pause" {
			j.State = "paused"
		}
		for i := range j.Tasks {
			t := &j.Tasks[i]
			if t.State == "running" {
				t.State = "interrupted"
				last := &t.Attempts[len(t.Attempts)-1]
				if l := c.active[j.ID+"/"+t.ID]; l != nil {
					last.Tools = slices.Clone(l.toolLog)
				}
				last.End = time.Now().UTC()
				last.Reason = j.State
			}
			if j.State == "cancelled" && t.State != "done" {
				t.State = "cancelled"
			}
		}
	case "resume":
		if r.SandboxNetwork && j.Development != nil && j.Development.Sandbox {
			j.Development.SandboxNetwork = true
		}
		if j.State != "paused" && j.State != "blocked" {
			return conflict
		}
		if r.Blender {
			if j.Development == nil {
				return denied
			}
			j.Development.Blender = true
		}
		if r.Reviewer != "" {
			j.Reviewer = r.Reviewer
			j.task("review").Agent = r.Reviewer
		}
		if j.reusePlan() {
			return nil
		}
		for i := range j.Tasks {
			t := &j.Tasks[i]
			if t.State == "interrupted" || t.State == "failed" || (t.ID == "review" && r.Reviewer != "") {
				if t.State == "failed" && t.Kind == "work" && len(j.Spec.MCP) == 0 {
					t.Strategy = alternate(t.Strategy)
				}
				// An explicit resume starts a fresh retry window, retaining the
				// previous attempts and their costs for the activity panel.
				t.RetryFrom = len(t.Attempts)
				t.Next = time.Time{}
				t.State = "ready"
				t.Reason = ""
			}
		}
		j.State = "running"
		j.Reason = ""
	case "answer":
		if j.State != "waiting_input" || strings.TrimSpace(r.Value) == "" || len(r.Value) > 8192 {
			return invalid
		}
		j.Clarifications = append(j.Clarifications, Clarification{Question: j.Question, Summary: j.Summary, Options: j.Options, Answer: strings.TrimSpace(r.Value)})
		j.Options = nil
		j.Summary = ""
		if attempts := j.Tasks[0].Attempts; len(attempts) > 0 {
			attempts[len(attempts)-1].Reason = "clarification"
		}
		j.Question = ""
		j.State = "running"
		j.Stage = "planning"
		j.Tasks[0].State = "ready"
		j.Tasks[0].Result = ""
	case "assign":
		if j.coordinating() {
			return conflict
		}
		if j.State != "waiting_plan" && j.State != "blocked" && j.State != "paused" && !(j.State == "running" && j.Spec.Mode == Developer && j.task(r.Task) != nil && j.task(r.Task).Kind == "work") {
			return conflict
		}
		t := j.task(r.Task)
		if t == nil || t.Kind == "verify" || t.State == "done" || t.State == "running" {
			return conflict
		}
		if _, ok := j.Team[r.Value]; !ok {
			return denied
		}
		if !j.independent(t, r.Value) {
			return denied
		}
		t.Pinned = true
		t.Agent = r.Value
		t.Next = time.Time{}
		t.Reason = ""
	case "approve":
		if j.Spec.RunOnly && j.State == "waiting_plan" {
			return denied
		}
		if !sourceMatches(c.root, *j) {
			return foundation.ErrSource
		}
		switch j.State {
		case "waiting_plan":
			j.State = "running"
		case "waiting_release":
			if j.Development != nil && !j.checkedRevision() {
				return conflict
			}
			j.State = "completed"
			j.Stage = "released"
		default:
			return conflict
		}
	case "reject":
		if !slices.Contains([]string{"waiting_plan", "waiting_release", "needs_revision"}, j.State) {
			return conflict
		}
		j.State = "rejected"
	case "revise":
		if j.State != "needs_revision" || len(r.Value) > 4096 || j.Revisions >= maxRevisions {
			return conflict
		}
		// Network retries and interruptions are not review rounds.
		j.Revisions++
		j.Memory = nil
		trimVerification(j)
		j.Development = nil
		for i := range j.Tasks {
			t := &j.Tasks[i]
			if t.Kind != "work" {
				continue
			}
			t.State = "ready"
			t.RetryFrom = len(t.Attempts)
			t.Prompt += "\nИсправь замечания: " + j.Report + "\n" + r.Value
			t.Result = ""
			// Keep the last validated files until their owner updates them.
		}
		j.State = "waiting_plan"
		j.Stage = "revision"
		j.Reason = ""
		j.Report = ""
	default:
		return invalid
	}
	return nil
}
