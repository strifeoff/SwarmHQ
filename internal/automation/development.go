package automation

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agentum/internal/devloop"
	"github.com/google/uuid"
)

const maxRepairs = 4

// Created only after the local user approves this exact job and version.
// Never part of Spec (which can also come from a scheduled operator).
type Development struct {
	Sandbox, SandboxNetwork bool `json:",omitempty"`
	ClientTools             bool `json:",omitempty"`
	Blender                 bool `json:",omitempty"`
	Runs                    []Trial
	Repairs                 int
}
type Trial struct {
	Revision        string `json:",omitempty"`
	Task, Directory string
	devloop.Result
}

func (d *Development) passed() bool { return len(d.Runs) > 0 && d.Runs[len(d.Runs)-1].Passed }

func (j *Job) webBuild() (Trial, string) {
	if j.Spec.Mode != Developer || j.State != "completed" || j.Development == nil || !j.Development.passed() {
		return Trial{}, ""
	}
	runs := j.Development.Runs
	last := runs[len(runs)-1]
	return last, last.WebDir()
}

// Only serve verified web output. The client cannot specify a path, command or port.
func (c *Controller) Preview(id string, version int64, stop bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	j, ok := c.jobs[id]
	if !ok || j.Version != version || c.ctx.Err() != nil {
		return "", conflict
	}
	if stop {
		if p := c.previews[id]; p != nil {
			p.Close()
			delete(c.previews, id)
		}
		return "", nil
	}
	trial, dir := j.webBuild()
	if dir == "" || !c.developmentAllowed() {
		return "", denied
	}
	t := j.task(trial.Task)
	if t == nil || t.Kind != "verify" || t.State != "done" || len(t.Attempts) == 0 {
		return "", conflict
	}
	attempt := t.Attempts[len(t.Attempts)-1].ID
	if _, err := uuid.Parse(attempt); err != nil {
		return "", conflict
	}
	name := fmt.Sprintf("Agentum-dev-%s-%02d", attempt[:8], len(j.Development.Runs))
	if filepath.Clean(trial.Directory) != filepath.Join(c.root, name) {
		return "", conflict
	}
	if p := c.previews[id]; p != nil {
		return p.URL, nil
	}
	root, err := os.OpenRoot(c.root)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if fi, e := root.Lstat(name); e != nil || !fi.IsDir() {
		return "", os.ErrNotExist
	}
	project, err := root.OpenRoot(name)
	if err != nil {
		return "", err
	}
	defer project.Close()
	p, err := devloop.StartPreview(project, dir)
	if err != nil {
		return "", err
	}
	if c.previews == nil {
		c.previews = make(map[string]*devloop.Preview)
	}
	c.previews[id] = p
	return p.URL, nil
}

func (c *Controller) AllowsLocalDevelopment() bool { return c.developmentAllowed() }
func (c *Controller) developmentAllowed() bool {
	r, ok := c.runtime.(interface{ AllowsDevelopment() bool })
	return ok && r.AllowsDevelopment()
}

func trimVerification(j *Job) {
	n := 0
	for _, t := range j.Tasks {
		if t.Kind == "work" || t.Kind == "plan" {
			j.Tasks[n] = t
			n++
		}
	}
	j.Tasks = j.Tasks[:n]
}

func appendVerification(j *Job, deps []string) {
	n := len(j.Development.Runs) + 1
	j.Tasks = append(j.Tasks, Task{Kind: "verify", State: "ready", Assignment: Assignment{
		ID: fmt.Sprintf("@verify-%d", n), Agent: j.Spec.Lead, Depends: deps,
		Prompt:   "Запись файлов, установка зависимостей, сборка, тесты и запуск",
		Criteria: "Выполнены все обязательные проверки без ошибок",
	}})
	j.Stage = "verification"
}

func (c *Controller) startVerification(key string, j Job, t *Task) {
	if j.Development == nil || j.Spec.Mode != Developer || !c.developmentAllowed() {
		j.State = "blocked"
		j.Reason = "permission_denied"
		_ = c.save(&j, "verification.denied")
		return
	}
	// Serialise local builds, even if the user started several dialogs.
	for _, active := range c.active {
		if active.Worker == "@verification" {
			return
		}
	}
	attempt := Attempt{ID: uuid.NewString(), Agent: t.Agent, Worker: "@verification", Start: time.Now().UTC()}
	name := fmt.Sprintf("Agentum-dev-%s-%02d", attempt.ID[:8], len(j.Development.Runs)+1)
	t.Attempts = append(t.Attempts, attempt)
	t.State = "running"
	t.Reason = ""
	j.Stage = "verification"
	j.Stacks = stackNames(candidateFiles(j))
	j.notice(t.ID, "verify", "Проверка текущей версии · "+strings.Join(j.Stacks, ", "))
	trial := Trial{Revision: j.revision(), Task: t.ID, Directory: filepath.Join(c.root, name)}
	if j.backgroundBlender() {
		trial.Directory = c.blenderWork(j)
		t.Prompt = "Проверка сохранённых сцен и результатов рендера в Blender"
	}
	j.Development.Runs = append(j.Development.Runs, trial)
	if c.save(&j, "verification.started") != nil {
		return
	}
	ctx, cancel := context.WithTimeout(c.ctx, 30*time.Minute)
	l := &lease{Live: Live{Job: j.ID, Task: t.ID, Worker: attempt.Worker, Phase: "verifying", Tools: []string{"Создание рабочей копии"}}, cancel: cancel, attempt: attempt.ID}
	c.active[key] = l
	update := func(s devloop.Step) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.active[key] != l || ctx.Err() != nil {
			return
		}
		l.LastActivity = time.Now().UTC()
		l.Tools = []string{s.Name}
		l.Text = s.Output
	}
	c.wg.Go(func() {
		defer cancel()
		files := candidateFiles(j)
		var result devloop.Result
		var base map[string]string
		if j.Spec.Pipeline == "maintenance" {
			base = projectBase(c.root, files)
		}
		err := checkChanges(j, nil)
		if j.backgroundBlender() {
			result = devloop.VerifyBlender(ctx, c.blenderWork(j), j.Summary+"\n"+j.Spec.Goal, update)
		} else if len(files) == 0 || err != nil {
			result.Steps = []devloop.Step{{Name: "Создание проекта", Status: "failed", Code: -1, Output: "Не созданы корректные исходные файлы."}}
		} else if _, err = c.writeCandidate(name, files); err != nil {
			result.Blocked = true
			result.Steps = []devloop.Step{{Name: "Запись файлов", Status: "failed", Code: -1, Output: "Не удалось записать проект. Проверьте права, пути и свободное место."}}
		} else {
			if j.Development.Sandbox {
				result = devloop.RunDocker(ctx, files, j.Development.SandboxNetwork, update)
			} else {
				result = devloop.Run(ctx, trial.Directory, update)
			}
			result.Steps = append([]devloop.Step{{Name: "Запись файлов", Status: "passed", Output: fmt.Sprintf("Записано файлов: %d", len(files))}}, result.Steps...)
		}
		if ctx.Err() != nil {
			result.Passed = false
			result.Blocked = true
			result.Steps = append(result.Steps, devloop.Step{Name: "Остановка", Code: -1, Status: "failed", Output: ctx.Err().Error()})
		}
		c.finishVerification(key, l, result, base)
	})
}

func (c *Controller) finishVerification(key string, l *lease, res devloop.Result, bases ...map[string]string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active[key] != l {
		return
	}
	delete(c.active, key)
	defer c.signal()
	j := clone(c.jobs[l.Job])
	t := j.task(l.Task)
	if t == nil || t.State != "running" || j.State != "running" || t.Attempts[len(t.Attempts)-1].ID != l.attempt {
		return
	}
	last := &t.Attempts[len(t.Attempts)-1]
	last.End = time.Now().UTC()
	d := j.Development
	d.Runs[len(d.Runs)-1].Result = res
	var summary strings.Builder
	for _, step := range res.Steps {
		last.Tools = append(last.Tools, step.Name)
		fmt.Fprintf(&summary, "%s · %s · код %d\n", step.Name, step.Status, step.Code)
		if step.Output != "" {
			cap := 600
			if step.Status != "passed" {
				cap = 6000
			}
			runes := []rune(step.Output)
			summary.WriteString(string(runes[max(0, len(runes)-cap):]) + "\n")
		}
	}
	t.Result = summary.String()
	t.State = "done"
	event := "verification.finished"
	switch {
	case c.ctx.Err() != nil:
		t.State = "interrupted"
		j.State = "paused"
		j.Reason = "interrupted"
	case res.Blocked:
		t.State = "failed"
		last.Reason = "environment"
		t.Reason = last.Reason
		j.State = "blocked"
		j.Reason = last.Reason
		j.Report = t.Result
	case !res.Passed && j.Spec.RunOnly:
		t.State = "failed"
		j.State = "blocked"
		j.Report = t.Result
		j.Reason = "check_failed"
	case !res.Passed:
		j.notice(t.ID, "gate", "Приёмка отложена · проверка не прошла")
		t.Reason = "check_failed"
		last.Reason = t.Reason
		queueRepair(&j, t, t.Result)
	case res.Passed:
		if !j.checkedRevision() {
			t.State = "failed"
			t.Reason = "revision_changed"
			j.State = "blocked"
			j.Reason = t.Reason
			j.notice(t.ID, "gate", "Проект изменился во время проверки. Повторите запуск.")
			break
		}
		j.notice(t.ID, "verified", "Проверки пройдены на текущей версии")
		if len(bases) > 0 {
			j.VerifiedBase = bases[0]
		}
		j.Report = ""
		j.Reason = ""
		if err := prepareReview(&j); err != nil {
			queueRepair(&j, t, err.Error())
		}
	}
	if c.save(&j, event) == nil && j.State != "running" {
		if n, ok := c.runtime.(interface{ Notice(string) }); ok {
			n.Notice(j.State)
		}
	}
}
