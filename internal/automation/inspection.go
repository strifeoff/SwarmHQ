package automation

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"agentum/internal/core"
	"agentum/internal/foundation"
)

// Inspection is scoped to the immutable job snapshot used to build this call.
type Inspector struct {
	job       Job
	files     map[string]string
	mu        sync.Mutex
	remaining int
}
type inspectTool struct {
	*Inspector
	name, description string
}

func (i *Inspector) Exhausted() bool { i.mu.Lock(); defer i.mu.Unlock(); return i.remaining <= 0 }
func (i *Inspector) Tools() []core.Tool {
	var out []core.Tool
	for _, pair := range [][2]string{
		{"list_project_files", "Имена файлов текущего снимка"},
		{"read_file_range", "Строки файла от start до end включительно (с 1, до 120 строк)"},
		{"get_file_summary", "Версия, владелец, контракты и зависимости файла"},
		{"get_changes", "Изменённый фрагмент файла или список изменений"},
		{"get_test_results", "Результаты команд последнего запуска"},
		{"get_build_errors", "Последние ошибки локального запуска"},
		{"get_agent_status", "Состояние и поручения исполнителей"},
		{"get_project_status", "План, этап и итоги проверок"},
	} {
		out = append(out, inspectTool{i, pair[0], pair[1]})
	}
	return out
}
func (t inspectTool) Name() string        { return t.name }
func (t inspectTool) Description() string { return t.description }
func (t inspectTool) Parameters() map[string]any {
	props := map[string]any{}
	req := []string{}
	if t.name == "read_file_range" || t.name == "get_file_summary" || t.name == "get_changes" {
		props["path"] = map[string]string{"type": "string"}
		if t.name != "get_changes" {
			req = append(req, "path")
		}
	}
	if t.name == "read_file_range" {
		for _, n := range []string{"start", "end"} {
			props[n] = map[string]any{"type": "integer", "minimum": 1}
			req = append(req, n)
		}
	}
	return map[string]any{"type": "object", "properties": props, "required": req, "additionalProperties": false}
}
func (t inspectTool) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var q struct {
		Path  string `json:"path,omitempty"`
		Start int    `json:"start,omitempty"`
		End   int    `json:"end,omitempty"`
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if foundation.DecodeStrict(args, &q) != nil {
		return "", denied
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.remaining <= 0 {
		return "Лимит чтения этого вызова исчерпан. Укажи, что осталось непроверенным.", nil
	}
	body, ok := t.files[q.Path]
	if q.Path != "" && !ok {
		return "", denied
	}
	j := t.job
	var s string
	switch t.name {
	case "list_project_files":
		s = payload(exportNames(t.files))
	case "read_file_range":
		lines := strings.Split(body, "\n")
		if !ok || q.Start < 1 || q.Start > len(lines) || q.End < q.Start || q.End-q.Start >= 120 {
			return "", fmt.Errorf("%w. Укажите start и end от 1 до %d включительно, не более 120 строк за раз", invalid, len(lines))
		}
		s = strings.Join(lines[q.Start-1:min(q.End, len(lines))], "\n")
	case "get_file_summary":
		if !ok {
			return "", denied
		}
		if j.Memory != nil {
			s = payload(j.Memory.Files[q.Path])
		} else {
			s = payload(fileNote(q.Path, body, t.files))
		}
	case "get_changes":
		if !ok {
			s = payload(j.manifest("", 6000))
		} else {
			s = j.fileDigest(q.Path)
		}
	case "get_test_results", "get_build_errors":
		s = j.checksText(t.name == "get_build_errors")
	case "get_agent_status":
		for _, a := range j.Tasks {
			s += fmt.Sprintf("%s %s %s %s\n", a.Agent, a.ID, a.State, excerpt(a.Result, 260))
		}
	case "get_project_status":
		s = j.Stage + "\n" + excerpt(j.Summary, 2200) + "\n" + j.checksText(false)
	default:
		return "", denied
	}
	s = excerpt(s, min(8192, t.remaining))
	t.remaining -= len(s)
	return s, nil
}
func (j Job) checksText(errorsOnly bool) string {
	if j.Development == nil || len(j.Development.Runs) == 0 {
		return "Команды проекта и тесты не запускались."
	}
	var lines []string
	for _, s := range j.Development.Runs[len(j.Development.Runs)-1].Steps {
		if errorsOnly && s.Status == "passed" {
			continue
		}
		size := 300
		if s.Status != "passed" {
			size = 3200
		}
		lines = append(lines, fmt.Sprintf("%s · %s · код %d\n%s", s.Name, s.Status, s.Code, excerpt(s.Output, size)))
	}
	if len(lines) == 0 {
		return "Нет зарегистрированных результатов по запросу."
	}
	return strings.Join(lines, "\n")
}
func (j Job) withInspection(c Call) Call {
	if j.Optimization == nil || !j.Optimization.OnDemand || c.Placement.Class == "network" && !c.Placement.Tools {
		return c
	}
	c.Inspect = &Inspector{job: j, files: candidateFiles(j), remaining: min(j.Optimization.Context*4, 64000)}
	c.System += "\nМожно запросить конкретные строки и изменения через инструменты чтения текущего снимка. Сначала изучи переданную сводку. Не запрашивай повторно весь проект."
	return c
}
