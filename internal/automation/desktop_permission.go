package automation

import (
	"slices"
	"strings"
	"time"
)

// Older saved routing decisions have no permission discriminator. Only match
// explicit desktop wording in a permission request, never a regular reply.
func (d *Directive) normalizePermission() {
	if d == nil || d.Action != "request_permission" || d.Permission != "" {
		return
	}
	text := strings.ToLower(d.Text + " " + d.Reason)
	for _, phrase := range []string{"управление пк", "управления пк", "управлению пк", "управление компьютером", "управлению компьютером", "управления компьютером", "управление вашим компьютером", "управлению вашим компьютером", "управления вашим компьютером", "управление мышью", "desktop control", "computer control", "control your computer"} {
		if strings.Contains(text, phrase) {
			d.Permission = "desktop"
			return
		}
	}
	d.Permission = "other"
}

// Only the completed, read-only routing turn can be upgraded. The original
// goal, history, agent, binding and project all come from the stored job.
func (j *Job) decideDesktop(r Request, cat Catalog) error {
	if j.Version != r.Version || j.State != "completed" || j.Stage != "directed" || j.Spec.Mode != Single || j.Spec.Direct == nil || j.Published ||
		j.Spec.RoleGrant != "" || j.Spec.Desktop || len(j.Tasks) != 1 || j.Tasks[0].Kind != "direct" || j.Tasks[0].State != "done" || j.Decision == nil {
		return conflict
	}
	j.Decision.normalizePermission()
	if j.Decision.Action != "request_permission" || j.Decision.Permission != "desktop" {
		return denied
	}
	if r.Action == "deny_desktop" {
		j.State = "cancelled"
		j.Stage = "desktop_denied"
		j.Report = "Доступ к ПК отклонён. Задание остановлено."
	} else {
		id := j.Spec.Lead
		owner := j.Team[id]
		if !r.Spec.Desktop || r.Spec.RoleGrant == "" || r.Spec.DesktopRole != id || len(r.Spec.ChatRoles) != 1 || r.Spec.ChatRoles[0] != owner.Name || len(r.Targets) != 1 {
			return denied
		}
		p, ok := cat.find(owner.Model)
		if !ok || p.Binding == "" || p.Binding != j.Bindings[id] || p.Binding != r.Targets[owner.Name] ||
			!slices.ContainsFunc(cat.Roles, func(a Agent) bool { return a.Name == owner.Name && a.Model == owner.Model && !a.Disabled }) {
			return owner.problem(conflict, "роль или адрес модели изменились. Верните исходную модель перед продолжением")
		}
		if r.Spec.External != (p.Class != "local") || r.Spec.External && !j.Spec.External {
			return denied
		}
		if slices.Contains(j.Spec.Direct.Capabilities, "attachments") && len(j.Spec.Images) == 0 && j.Spec.AttachmentText == "" {
			return owner.problem(conflict, "исходные вложения недоступны. Прикрепите их к новому запросу")
		}
		j.Spec.Desktop = true
		j.Spec.DesktopRole = id
		j.Spec.RoleGrant = r.Spec.RoleGrant
		if err := routeAccess(j.Spec, owner, p); err != nil {
			return err
		}
		j.State = "running"
		j.Stage = "answer"
		j.Report = ""
		j.Tasks = append(j.Tasks, Task{Kind: "single", State: "ready", Assignment: Assignment{ID: "desktop", Agent: id, Prompt: j.Spec.Goal, Criteria: "Проверить результат работы на ПК"}})
	}
	j.Spec.Direct = nil
	j.Decision = nil
	j.Focus = ""
	j.Version++
	j.Updated = time.Now().UTC()
	return nil
}
