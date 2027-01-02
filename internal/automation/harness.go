package automation

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

type Route struct {
	Recall                []Reference
	Intent, Pipeline      string
	Paths, Stack, Scripts []string
	Git, Partial          bool
	Count                 int
	Memory                []string
}

var sensitive = regexp.MustCompile(`(?i)(-----BEGIN .*PRIVATE KEY|(?:api[_-]?key|access[_-]?token|password|authorization|client_secret|bot_token)\s*["']?\s*[:=]\s*\S|sk-[a-zA-Z0-9_-]{18}|gh[pousr]_[a-zA-Z0-9]{16}|://[^/\s]+:[^/\s]+@)`)
var manifests = map[string]string{"package.json": "Node.js", "go.mod": "Go", "requirements.txt": "Python", "pyproject.toml": "Python", "cargo.toml": "Rust", "index.html": "Web", "main.py": "Python"}

func ignoreFolder(name string) bool {
	name = strings.ToLower(name)
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "agentum-") || !safeName(name+"/check.js")
}
func scanProject(dir, goal string, limit int) (out Route, all map[string]Source) {
	all = map[string]Source{}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return
	}
	defer root.Close()
	_, err = root.Lstat(".git")
	out.Git = err == nil
	type rank struct {
		path  string
		score int
	}
	var files []rank
	goal = strings.ToLower(goal)
	words := strings.FieldsFunc(goal, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	size, visited := 0, 0
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			out.Partial = true
			return nil
		}
		if p == "." {
			return nil
		}
		visited++
		if visited > 10000 || len(all) >= limit || size > 16<<20 {
			out.Partial = true
			return fs.SkipAll
		}
		if d.IsDir() {
			if ignoreFolder(d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		name := strings.ToLower(p)
		if !safeName(p) || strings.HasPrefix(name, ".") || strings.Contains(name, "role-library") || strings.Contains(name, ".min.") || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		s, e := read(root, p)
		if e != nil || sensitive.MatchString(s.Text) {
			out.Partial = true
			return nil
		}
		size += len(s.Text)
		all[p] = s
		score := -strings.Count(p, "/")
		if stack := manifests[name]; stack != "" {
			out.Stack = append(out.Stack, stack)
			score += 40
		}
		if name == "package.json" {
			var pkg struct{ Scripts map[string]string }
			if json.Unmarshal([]byte(s.Text), &pkg) == nil {
				for script := range pkg.Scripts {
					out.Scripts = append(out.Scripts, script)
				}
				sort.Strings(out.Scripts)
			}
		}
		if strings.Contains(name, "test") || strings.HasPrefix(name, "readme") {
			score += 2
		}
		if strings.Contains(goal, name) {
			score += 1200
		}
		if strings.Contains(goal, path.Base(name)) {
			score += 1000
		}
		for _, w := range words[:min(32, len(words))] {
			if len(w) >= 3 && strings.Contains(name, w) {
				score += 20
			}
		}
		files = append(files, rank{p, score})
		return nil
	})
	if err != nil {
		out.Partial = true
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].score > files[j].score })
	out.Count = len(files)
	size = 0
	for _, f := range files {
		n := len(all[f.path].Text)
		if len(out.Paths) >= 24 || size+n > 96<<10 {
			out.Partial = true
			continue
		}
		out.Paths = append(out.Paths, f.path)
		size += n
	}
	return
}

// Match a request at the start of the message. An example in the middle of
// "объясни, как мы сделаем ..." must not start a development job.
var buildRequest = regexp.MustCompile(
	`^(?:(?:привет|так|ну|а|теперь|давай|давайте|пожалуйста|вместе|мы|с тобой|лучше|попробуем) )*` +
		`(?:сделаем|разработаем|создадим|напишем|реализуем|соберем|сделай|создай|разработай|напиши|` +
		`(?:хочу|можешь|можете|сможешь|предлагаю|нужно|надо|давай|давайте) (?:мне |нам |пожалуйста )?` +
		`(?:сделать|создать|разработать|написать|реализовать|собрать)) (.+)$`)

var smallEdit = regexp.MustCompile(`^(?:(?:эту|этот|мне|нам|пожалуйста) )*(?:кнопк|заголов|цвет |шрифт|текст |отступ|фон |потемнее|побольше|поменьше|светлее|крупнее|темнее)`)

func explicitControl(goal string) string {
	g := strings.Trim(strings.ToLower(strings.TrimSpace(goal)), ".!? ")
	switch g {
	case "статус", "что сейчас происходит", "как дела", "прогресс", "status", "что готово", "что уже сделано":
		return "status"
	case "пауза", "приостанови", "pause":
		return "pause"
	case "стоп", "останови", "отмени задачу", "stop":
		return "cancel"
	case "продолжи", "продолжай", "возобнови", "resume":
		return "resume"
	case "откати", "откати изменения", "undo":
		return "undo"
	}
	return ""
}

// Legacy workspace clients still call Route with no explicit choice.
func classify(goal string) string {
	if command := explicitControl(goal); command != "" {
		return command
	}
	g := strings.Trim(strings.ToLower(strings.TrimSpace(goal)), ".!? ")
	has := func(keys ...string) bool {
		for _, k := range keys {
			if strings.Contains(g, k) {
				return true
			}
		}
		return false
	}
	if has("без изменений", "только план", "составь план", "спланируй", "предложи план") {
		return "plan"
	}
	if strings.HasPrefix(g, "как ") || strings.HasPrefix(g, "почему ") || strings.HasPrefix(g, "что делает") || strings.HasPrefix(g, "объясни") {
		return "inspect"
	}
	words := strings.FieldsFunc(strings.ReplaceAll(g, "ё", "е"), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if m := buildRequest.FindStringSubmatch(strings.Join(words, " ")); m != nil {
		object := strings.TrimPrefix(strings.TrimPrefix(m[1], "мне "), "нам ")
		switch {
		case strings.HasPrefix(object, "план "), object == "план":
			return "plan"
		case strings.HasPrefix(object, "как "), strings.HasPrefix(object, "почему "), strings.HasPrefix(object, "что "):
			return "inspect"
		case has("в текущем проекте", "в существующем проекте", "в этом проекте"):
			return "team"
		case has("с нуля", "новый проект"):
			return "new"
		case smallEdit.MatchString(object), has("в файле"):
			return "quick"
		default:
			return "new"
		}
	}
	if has("запусти тест", "прогони тест", "собери и запусти") {
		return "run"
	}
	if has("исправь", "измени", "добавь", "перепиши", "замени", "поменяй", "удали", "переименуй", "почини", "implement ", "fix ", "change ", "update ", "доработай", "обнови ") {
		if has("модуль", "архитектур", "рефактор", "интеграци", "функционал", "систему", "авторизаци", "во всём", "во всем") || len([]rune(g)) > 240 {
			return "team"
		}
		return "quick"
	}
	if has("объясни", "почему", "расскажи", "подскажи", "покажи", "как ", "что ", "проанализируй", "изучи", "найди ", "explain ", "how ", "what ") || strings.HasSuffix(strings.TrimSpace(goal), "?") {
		return "inspect"
	}
	if has("сделай ", "сделать ") && has("кнопк", "текст ", "заголов", "потемнее", "побольше", "поменьше", "светлее", "крупнее", "темнее", "шрифт", "отступ", "цвет ", "в файле") {
		return "quick"
	}
	if has("создай", "сделай", "сделать", "разработай", "напиши", "create ", "build ", "новый проект") {
		return "new"
	}
	if has("запусти", "протестируй", "проверь тест", "run tests", "собери проект") {
		return "run"
	}
	if has("деплой", "разверни", "deploy") {
		return "deploy"
	}
	if has("рефактор", "реализуй", "внедри", "переработай", "интегрируй") {
		return "team"
	}
	return "consult"
}

func (c *Controller) Route(goal, choice string) Route {
	if choice == "control" {
		return Route{Intent: explicitControl(goal)}
	}
	intent := choice
	if choice == "" || choice == "auto" {
		intent = classify(goal)
	}
	switch intent {
	case "new", "consult":
		c.mu.Lock()
		defer c.mu.Unlock()
		return Route{Intent: intent, Pipeline: "initial", Recall: c.recalls(goal)}
	case "pause", "resume", "cancel", "status", "undo":
		return Route{Intent: intent, Pipeline: "initial"}
	}
	r, _ := scanProject(c.root, goal, 1024)
	r.Intent = intent
	r.Pipeline = "maintenance"
	if len(r.Paths) == 0 {
		r.Pipeline = "initial"
	}
	// Persisted checkpoints give project-local memory without replaying private dialogues.
	c.mu.Lock()
	defer c.mu.Unlock()
	r.Recall = c.recalls(goal)
	var recent []Job
	for _, j := range c.jobs {
		if j.Applied && !j.RolledBack && !sensitive.MatchString(j.Spec.Goal) {
			recent = append(recent, j)
		}
	}
	sort.Slice(recent, func(i, k int) bool { return recent[i].Updated.After(recent[k].Updated) })
	for _, j := range recent[:min(3, len(recent))] {
		r.Memory = append(r.Memory, j.Updated.Local().Format("02.01 15:04")+" · "+excerpt(j.Spec.Goal, 140)+" · "+strings.Join(exportNames(candidateChanges(j)), ", "))
	}
	return r
}

func editStep(j *Job, r Request) error {
	if j.Spec.Mode != Developer || j.Applied || j.Spec.RunOnly || j.State != "running" && j.State != "waiting_plan" && j.State != "blocked" && j.State != "paused" {
		return conflict
	}
	t := j.task(r.Task)
	if t == nil || t.Kind != "work" {
		return invalid
	}
	switch r.Action {
	case "hold_step":
		if t.State != "ready" && t.State != "running" {
			return conflict
		}
		if t.State == "running" && len(t.Attempts) > 0 {
			a := &t.Attempts[len(t.Attempts)-1]
			a.End = time.Now().UTC()
			a.Reason = "paused"
		}
		t.State = "held"
	case "resume_step":
		if t.State != "held" {
			return conflict
		}
		t.State = "ready"
		t.RetryFrom = len(t.Attempts)
		t.Next = time.Time{}
		t.Reason = ""
	case "remove_step":
		if len(t.Attempts) != 0 || len(t.Changes) > 0 {
			return conflict
		}
		count := 0
		for _, v := range j.Tasks {
			if v.Kind == "work" {
				count++
			}
			for _, dep := range v.Depends {
				if dep == r.Task {
					return conflict
				}
			}
		}
		if count < 2 {
			return conflict
		}
		for i, v := range j.Tasks {
			if v.ID == r.Task {
				j.Tasks = append(j.Tasks[:i], j.Tasks[i+1:]...)
				break
			}
		}
	default:
		return invalid
	}
	return nil
}

func amend(j *Job, r Request) error {
	if j.coordinating() {
		return conflict
	}
	if j.Spec.Mode != Developer || j.Spec.RunOnly || j.Spec.Pipeline == "onboarding" || strings.TrimSpace(r.Value) == "" || len(r.Value) > 8192 || j.Applied {
		return invalid
	}
	if j.State != "waiting_plan" && j.State != "running" && j.State != "paused" && j.State != "blocked" && j.State != "needs_revision" && j.State != "waiting_release" {
		return conflict
	}
	var deps []string
	for _, t := range j.Tasks {
		if t.Kind == "work" {
			deps = append(deps, t.ID)
		} else if t.State == "running" {
			return conflict
		}
	}
	if len(deps) == 0 {
		return conflict
	}
	trimVerification(j)
	if r.Task == "" {
		if len(deps) >= maxTasks {
			return conflict
		}
		id := fmt.Sprintf("extra-%d", j.Version)
		if j.task(id) != nil {
			return conflict
		}
		agent := j.Spec.Lead
		if r.Agent.ID != "" {
			if _, ok := j.Team[r.Agent.ID]; !ok {
				return denied
			}
			agent = r.Agent.ID
		}
		j.Tasks = append(j.Tasks, Task{Kind: "work", State: "ready", Assignment: Assignment{ID: id, Agent: agent, Depends: deps, Prompt: r.Value, Criteria: "Выполнить дополнение пользователя с учётом предыдущих результатов. Для правки существующего результата уточните его исходный этап."}})
	} else {
		t := j.task(r.Task)
		if t == nil || t.Kind != "work" || len(t.Prompt)+len(r.Value) > 24000 {
			return conflict
		}
		t.Prompt += "\nУточнение пользователя: " + r.Value
		dirty := map[string]bool{t.ID: true}
		for i := 0; i < len(j.Tasks); i++ {
			for _, v := range j.Tasks {
				for _, d := range v.Depends {
					if dirty[d] {
						dirty[v.ID] = true
					}
				}
			}
		}
		for i := range j.Tasks {
			v := &j.Tasks[i]
			if !dirty[v.ID] {
				continue
			}
			if v.State == "running" && len(v.Attempts) > 0 {
				a := &v.Attempts[len(v.Attempts)-1]
				a.End = time.Now().UTC()
				a.Reason = "amended"
			}
			v.State = "ready"
			v.Result = ""
			v.Reason = ""
			v.RetryFrom = len(v.Attempts)
			v.Next = time.Time{}
			v.PendingWrites = nil
		}
	}
	j.ApplyError = ""
	if len(deps) > 0 && r.Task == "" {
		j.Spec.Quick = false
	}
	if j.State == "blocked" {
		for _, t := range j.Tasks {
			if t.State == "failed" || t.State == "interrupted" {
				return nil
			}
		}
	}
	j.Report = ""
	j.Reason = ""
	j.Memory = nil
	j.PriorReview = nil
	j.Stage = j.Spec.Pipeline + ".execution"
	if j.State != "waiting_plan" && j.State != "paused" {
		j.State = "running"
	}
	return nil
}
