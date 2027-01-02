package automation

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
)

// A response can contain several files plus JSON escaping. This guard is
// independent of the context window, per-file validation and token budgets.
const MaxAnswerBytes = 2 << 20
const MaxFileBytes = 256 << 10

type Intervention struct {
	At                         time.Time
	Task, Model, Rule, Message string
	Bytes                      int `json:",omitempty"`
}

func (j *Job) notice(task, rule, message string) {
	e := Intervention{At: time.Now().UTC(), Task: task, Rule: rule, Message: message}
	if t := j.task(task); t != nil {
		e.Model = j.Team[t.Agent].Model
	}
	j.addNotice(e)
}
func (j *Job) addNotice(e Intervention) {
	j.Interventions = append(j.Interventions, e)
	if len(j.Interventions) > 100 {
		j.Interventions = slices.Clone(j.Interventions[len(j.Interventions)-100:])
	}
}
func stackNames(files map[string]string) []string {
	var names []string
	for p := range files {
		name := strings.ToLower(path.Base(p))
		stack := manifests[name]
		if stack == "" {
			stack = map[string]string{".tsx": "TypeScript", ".ts": "TypeScript", ".mts": "TypeScript", ".go": "Go", ".py": "Python", ".rs": "Rust", ".html": "Web", ".vue": "Vue", ".jsx": "React"}[path.Ext(name)]
		}
		if stack != "" && !slices.Contains(names, stack) {
			names = append(names, stack)
		}
	}
	slices.Sort(names)
	return names
}

func (j Job) ruleProfile(p Placement) string {
	if o := j.Optimization; o != nil && o.Profiles[p.Ref] != "" {
		return o.Profiles[p.Ref]
	}
	if p.Class == "local" || p.Class == "network" && !p.ChatGPT {
		return "compact"
	}
	return "balanced"
}

func (j Job) applyRules(c *Call, t Task, formatOnly bool) {
	c.Profile = j.ruleProfile(c.Placement)
	if formatOnly || t.Kind == "direct" || t.Kind == "coordinate" {
		return
	}
	if t.Kind == "review" || t.Kind == "peer" || t.Kind == "audit" {
		// Independent review can read the pinned snapshot but cannot invoke
		// workspace writes, MCP or tools from the author's session.
		c.History = nil
		c.MCP = nil
		c.Board = nil
		c.Inbox = nil
		c.RoleGrant = ""
		c.Desktop = false
		c.ClientWorkspace = nil
		c.Blender = nil
		c.Agent.Instructions = ""
		c.System += "\nРаботай как независимый проверяющий. Сверяй выводы с текущими файлами и результатами запуска, отметь противоречия и непроверенные условия."
		if c.Profile == "strict" {
			c.System += " Приведи подтверждения по каждому критерию."
		}
		if c.Profile == "compact" {
			c.System += " Ограничь отчёт конкретными дефектами, проверками и необходимыми действиями."
		}
		return
	}
	if j.Spec.Mode != Developer || t.Kind != "work" && t.Kind != "repair" && t.Kind != "plan" {
		return
	}
	stacks := stackNames(candidateFiles(j))
	if len(stacks) > 0 {
		c.System += "\nСтек снимка: " + strings.Join(stacks, ", ") + "."
		if slices.Contains(stacks, "TypeScript") {
			c.System += " Проверь типы и совместимость импортов. Для npm предусмотрите typecheck, если применимо."
		}
		if slices.Contains(stacks, "Go") {
			c.System += " Сохрани модуль и совместимость пакетов, учитывай go test ./... ."
		}
		if slices.Contains(stacks, "Python") {
			c.System += " Для Python используй воспроизводимые тесты unittest или pytest."
		}
	}
	if c.Profile == "compact" {
		c.System += "\nИспользуй уже полученные фрагменты. Читай только недостающие строки. Не повторяй список файлов. Верни короткий result и только изменяемые файлы в схеме этапа."
	} else if c.Profile == "strict" {
		c.System += "\nСопоставь каждый критерий с проверкой. Перечисли в результате непроверенные условия и фактические ошибки. Не выдавай предположения за результаты запуска."
	}
	if n := len(t.Attempts); n > 1 {
		prev := t.Attempts[n-2]
		switch prev.Reason {
		case "no_progress", "step_limit":
			c.System += "\nЧтение уже прерывалось. Начни с конкретного недостающего диапазона, не обходи дерево заново. Закончи решение по имеющимся данным, укажи ограничения."
		case "response_size":
			c.System += "\nПрежняя выдача слишком велика. Исключи встроенные бинарные данные, повторы и неизменённые файлы. Сформируй компактную реализацию."
		}
	}
}

func (j Job) safeStrategyRetry(t *Task, last *Attempt) bool {
	return (t.Kind == "work" || t.Kind == "repair" || t.Kind == "review") && last.WorkerDir == "" && len(t.PendingWrites) == 0 && (j.Development == nil || !j.Development.ClientTools && !j.Development.Blender)
}
func (j Job) revision() string { return checksum([]byte(payload(candidateFiles(j)))) }
func (j Job) checkedRevision() bool {
	if j.Development == nil || !j.Development.passed() {
		return false
	}
	trial := j.Development.Runs[len(j.Development.Runs)-1]
	// Legacy trials have no snapshot hash. Preserve already accepted exports.
	return trial.Revision == "" || trial.Revision == j.revision()
}

func mismatchContext(p, body, old string) string {
	line := 0
	lines := strings.Split(body, "\n")
	for _, part := range strings.Split(old, "\n") {
		part = strings.TrimSpace(part)
		if len(part) < 4 {
			continue
		}
		for i, s := range lines {
			if strings.Contains(s, part) {
				line = i
				break
			}
		}
		if line > 0 {
			break
		}
	}
	return fmt.Sprintf("Не найдено единственное совпадение old в %q. Используй точный фрагмент. Актуальные строки с %d (данные):\n%s", excerpt(p, 150), max(0, line-3)+1, excerpt(strings.Join(lines[max(0, line-3):min(len(lines), line+6)], "\n"), 1300))
}
