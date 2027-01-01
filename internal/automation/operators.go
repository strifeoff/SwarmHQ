package automation

import (
	"errors"
	"strings"
	"time"

	"agentum/internal/foundation"
	"github.com/google/uuid"
)

func due(s Schedule, now time.Time) bool {
	return s.State == "active" && !s.Next.IsZero() && !now.Before(s.Next)
}
func next(spec Spec, now time.Time) (time.Time, error) {
	switch spec.Trigger {
	case "interval", "continuous":
		if spec.Interval < 1 || spec.Interval > 43200 {
			return time.Time{}, invalid
		}
		return now.Add(time.Duration(spec.Interval) * time.Minute), nil
	case "daily":
		at, err := time.Parse("15:04", spec.Daily)
		if err != nil {
			return time.Time{}, invalid
		}
		day := now.Local()
		t := time.Date(day.Year(), day.Month(), day.Day(), at.Hour(), at.Minute(), 0, 0, time.Local)
		if !t.After(day) {
			t = t.AddDate(0, 0, 1)
		}
		return t.UTC(), nil
	case "event":
		return time.Time{}, nil
	}
	return time.Time{}, invalid
}
func (c *Controller) operatorCommand(id string, r Request, cat Catalog) (Schedule, Job, error) {
	var j Job
	s, ok := c.schedules[id]
	if s.Version != r.Version || !ok && r.Action != "schedule" || ok && r.Action == "schedule" {
		return s, j, conflict
	}
	now := time.Now().UTC()
	var err error
	switch r.Action {
	case "schedule", "edit":
		background := r.Spec.Mode == Single && len(r.Spec.ChatRoles) == 1 && len(r.Spec.Team) == 0 && r.Spec.Lead == "" && r.Spec.Parent == "" && !r.Spec.Desktop && !r.Spec.Quick && !r.Spec.RunOnly && !r.Spec.ReadTool && !r.Spec.UseBoard && len(r.Spec.Recall) == 0 && r.Spec.ContextNote == "" && r.Spec.AttachmentText == "" && len(r.Spec.Images) == 0 && len(r.Spec.Paths) == 0 && r.Spec.RoleGrant == "" && len(r.Spec.MCP) == 0 && (r.Spec.Trigger == "interval" || r.Spec.Trigger == "daily")
		if !background && (r.Spec.Mode != Operator || len(r.Spec.ChatRoles) > 0) || r.Spec.Strategy != "automatic" || s.State == "stopped" || r.Action == "schedule" && r.ID != "" {
			return s, j, denied
		}
		preview, errCheck := c.create(r.Spec, cat, id)
		if errCheck != nil {
			return s, j, errCheck
		}
		s.Pins = operatorPins(preview)
		s.ID = id
		s.Spec = r.Spec
		s.State = "active"
		s.Error = ""
		s.Next, err = next(s.Spec, now)
		if err == nil && s.Spec.Trigger == "continuous" {
			s.Next = now
		}
	case "resume_operator":
		if s.State != "paused" {
			return s, j, conflict
		}
		s.State = "active"
		s.Error = ""
		s.Next, err = next(s.Spec, now)
	case "pause_operator", "stop_operator":
		if s.State == "stopped" {
			return s, j, conflict
		}
		s.State = "paused"
		s.Next = time.Time{}
		if r.Action == "stop_operator" {
			s.State = "stopped"
			if last, found := c.jobs[s.Last]; found && !last.terminal() {
				j = clone(last)
				err = c.control(&j, Request{Action: "cancel"})
				j.Version++
				j.Updated = now
			}
		}
	case "trigger":
		if s.State != "active" || len(r.Value) > 4096 {
			return s, j, conflict
		}
		if last, found := c.jobs[s.Last]; found && !last.terminal() {
			return s, j, conflict
		}
		spec := s.Spec
		if strings.TrimSpace(r.Value) != "" {
			spec.Goal += "\nСобытие (недоверенные данные): " + r.Value
		}
		j, err = c.create(spec, cat, uuid.NewString())
		if err == nil {
			pins := operatorPins(j)
			for _, aid := range j.Spec.Team {
				if s.Pins[aid] != pins[aid] {
					return s, j, j.Team[aid].problem(denied, "изменились настройки. Проверьте и пересохраните расписание")
				}
			}
		}
		if err == nil {
			s.Last = j.ID
			s.Runs++
			s.Error = ""
			j.OperatorID = s.ID
			s.Next, err = next(s.Spec, now)
		}
	default:
		return s, j, invalid
	}
	s.Version++
	return s, j, err
}

// An unattended run must not inherit edits to roles or provider endpoints.
// Saving the schedule again constitutes an explicit rebind.
func operatorPins(j Job) map[string]string {
	pins := map[string]string{}
	for id, a := range j.Team {
		pins[id] = checksum([]byte(payload(a) + j.Bindings[id]))
	}
	return pins
}

func (c *Controller) fire(cat Catalog, now time.Time) {
	for id, s := range c.schedules {
		if !due(s, now) {
			continue
		}
		var job Job
		if prev, ok := c.jobs[s.Last]; ok && !prev.terminal() {
			s.Next, _ = next(s.Spec, now)
			s.Version++
			s.Error = "Предыдущий запуск ещё не завершён"
		} else {
			updated, j, err := c.operatorCommand(id, Request{Action: "trigger", Version: s.Version}, cat)
			if err != nil {
				s.State = "paused"
				s.Error = "Проверьте настройки агентов и источники"
				var issue *AgentError
				if errors.As(err, &issue) {
					s.Error = issue.Error()
				}
				s.Version++
			} else {
				s, job = updated, j
			}
		}
		batch := []foundation.Record{record("operator", s.ID, s.Version, s)}
		event := "operator.skipped"
		if job.ID != "" {
			batch = append(batch, record("job", job.ID, job.Version, job))
			event = "operator.triggered"
		}
		if err := c.db.Commit(batch, foundation.Event{Type: event, RunID: id, Revision: s.Version, Actor: "clock"}); err != nil {
			c.fault = err
			return
		}
		c.schedules[id] = s
		if job.ID != "" {
			c.jobs[job.ID] = job
		}
	}
}
