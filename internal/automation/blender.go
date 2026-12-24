package automation

import (
	"github.com/google/uuid"
	"path/filepath"
	"strings"
)

type BlenderRun struct{ Dir, Stage, Prompt string }

func blenderTools(tools map[string]string) bool {
	for k := range tools {
		if strings.HasSuffix(k, "_execute_blender_code") || strings.HasSuffix(k, "_execute_blender_code_for_cli") {
			return true
		}
	}
	return false
}

// A dedicated local Blender run is a separate, explicit grant. No MCP
// sessions are started on restart, and no executable/path comes from the model.
func blenderOnly(tools map[string]string) bool {
	for k := range tools {
		if !strings.HasPrefix(k, "mcp_blender_") {
			return false
		}
	}
	return blenderTools(tools)
}
func (j Job) backgroundBlender() bool { return j.Development != nil && j.Development.Blender }
func (c *Controller) blenderWork(j Job) string {
	if j.Spec.Mode != Developer || len(j.Spec.ChatRoles) == 0 || !blenderOnly(j.Spec.MCP) {
		return ""
	}
	id, err := uuid.Parse(j.ID)
	if err != nil {
		return ""
	}
	return filepath.Join(c.root, "Agentum-Blender-"+id.String()[:8], "work")
}
func (c *Controller) configureBlender(j *Job, t *Task, call *Call) {
	if !j.backgroundBlender() || len(call.MCP) == 0 {
		return
	}
	call.MCP = nil
	if t.Kind == "work" || t.Kind == "repair" {
		call.Blender = &BlenderRun{Dir: c.blenderWork(*j), Stage: t.ID, Prompt: t.Prompt}
		if t.Kind == "repair" {
			call.System = strings.ReplaceAll(call.System, "Не запускай команды.", "Исправь файлы в work инструментом blender_stage.")
			call.Blender.Prompt += "\n" + j.Summary
		}
		call.System += "\nРабота ведётся в Blender. Используй фоновый инструмент для исправления сцены и проверки. Вместо npm и main.py будут проверены файлы Blender. Не выдавай прежние файлы других задач за собственные изменения."
	} else {
		call.System += "\nПроект Blender. Бинарные файлы проверяются отдельно в рабочей папке. Оцени результаты реальных проверок. Не требуй npm или main.py."
	}
}
