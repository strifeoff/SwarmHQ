package automation

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

// Derived solely from files approved for this job. Never crawl the workspace.
type FileNote struct {
	Hash, Owner, API string
	Lines, Version   int
	Imports          []string `json:",omitempty"`
	Status           string
}
type ProjectMemory struct {
	Files         map[string]FileNote
	Base          map[string]string `json:",omitempty"`
	Analysis, Key string
	Reused        bool
}

func excerpt(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit] + "…"
}

var signatures = regexp.MustCompile(`(?m)^[ \t]*(?:(?:export|public|async|default|declare|abstract|static)\s+)*(?:(?:class|type|func|def|function|interface|enum)\s+|export\s+(?:const|let|var)\s+)[^\n{;]{1,140}`)
var imports = regexp.MustCompile(`(?:from\s+|import\s+|require\(\s*|import\(\s*|(?:src|href)\s*=\s*)["']([^"']{1,160})["']|(?m:^\s*(?:from|import)\s+([\w.]+))`)

func fileNote(name, body string, files map[string]string) FileNote {
	note := FileNote{Hash: checksum([]byte(body)), Version: 1, Lines: strings.Count(body, "\n") + 1, Status: "new"}
	note.API = excerpt(strings.Join(signatures.FindAllString(body, 12), " · "), 800)
	for _, m := range imports.FindAllStringSubmatch(body, 128) {
		dep := m[1]
		if m[2] != "" {
			dep = strings.ReplaceAll(m[2], ".", "/")
		}
		for _, dir := range []string{path.Dir(name), "."} {
			p := path.Join(dir, dep)
			for _, ext := range []string{"", ".ts", ".tsx", ".js", ".jsx", ".py", "/index.ts", "/index.js"} {
				target := p + ext
				if _, ok := files[target]; ok && target != name && !slices.Contains(note.Imports, target) {
					note.Imports = append(note.Imports, target)
				}
			}
		}
	}
	return note
}
func (j *Job) indexProject(previous map[string]string) {
	if j.Optimization == nil || j.Spec.Mode != Developer {
		return
	}
	files := candidateFiles(*j)
	if j.Memory == nil {
		j.Memory = &ProjectMemory{}
	}
	m := j.Memory
	owners := map[string]string{}
	for _, t := range j.Tasks {
		if t.Kind == "work" {
			for _, f := range t.Changes {
				owners[f.Path] = t.Agent
			}
		}
	}
	if previous == nil {
		previous = map[string]string{}
		for _, s := range j.Sources {
			previous[s.Path] = s.Text
		}
	}
	idx := map[string]FileNote{}
	base := map[string]string{}
	all := false
	for name, body := range files {
		old, known := m.Files[name]
		if known && old.Hash == checksum([]byte(body)) && m.Files != nil && len(files) == len(m.Files) {
			old.Status = "same"
			old.Owner = owners[name]
			idx[name] = old
			continue
		}
		f := fileNote(name, body, files)
		f.Owner = owners[name]
		if known {
			f.Version = old.Version
			if f.Hash == old.Hash {
				f.Status = "same"
			} else {
				f.Status = "changed"
				f.Version++
			}
		}
		if prior, ok := previous[name]; ok && prior != body {
			base[name] = prior
			f.Status = "changed"
		}
		if f.Status != "same" && (strings.HasSuffix(name, ".go") || strings.HasSuffix(name, ".mod") || name == "package.json" || name == "requirements.txt" || strings.Contains(name, "config.")) {
			all = true
		}
		idx[name] = f
	}
	for again := true; again; {
		again = false
		for p, f := range idx {
			if f.Status != "same" {
				continue
			}
			for _, dep := range f.Imports {
				if idx[dep].Status != "same" {
					f.Status = "affected"
					break
				}
			}
			if all {
				f.Status = "affected"
			}
			if f.Status == "affected" {
				idx[p] = f
				again = true
			}
		}
	}
	m.Files = idx
	m.Base = base
	m.Reused = false
	for _, f := range idx {
		if f.Status != "same" {
			m.Analysis = ""
			m.Key = ""
			break
		}
	}
}
func (j Job) prioritized(query string) []string {
	files := candidateFiles(j)
	paths := exportNames(files)
	score := func(name string) int {
		if strings.Contains(query, name) {
			return 0
		}
		if j.Memory != nil && j.Optimization != nil && j.Optimization.Incremental {
			switch j.Memory.Files[name].Status {
			case "changed":
				return 1
			case "affected":
				return 2
			case "same":
				return 7
			}
		}
		if name == "index.html" || name == "package.json" || name == "main.py" || name == "go.mod" {
			return 3
		}
		if strings.HasSuffix(name, ".md") || strings.Contains(name, "lock") {
			return 6
		}
		return 4
	}
	sort.SliceStable(paths, func(a, b int) bool { return score(paths[a]) < score(paths[b]) })
	return paths
}
func (j Job) manifest(query string, budget int) []string {
	var rows []string
	if j.Memory == nil {
		return rows
	}
	for _, name := range j.prioritized(query) {
		f := j.Memory.Files[name]
		row := fmt.Sprintf("%s · %s · %d L · v%d %s", name, f.Owner, f.Lines, f.Version, f.Status)
		if j.Optimization.Memory && f.Status != "same" {
			row += " " + excerpt(f.API, 220)
		}
		if budget < len(row) {
			rows = append(rows, "…")
			break
		}
		rows = append(rows, row)
		budget -= len(row)
	}
	return rows
}

func (j Job) sharedContext(t Task, c Call, data map[string]any) Call {
	o := j.Optimization
	if o == nil || !o.Memory || j.Spec.Mode != Developer || j.Spec.Pipeline == "onboarding" {
		return c
	}
	// Use only supplied sources, the worker's own files and explicit predecessors.
	scope := j
	scope.Tasks = nil
	for _, stage := range j.Tasks {
		if stage.Kind == "work" && (stage.ID == t.ID || slices.Contains(t.Depends, stage.ID)) {
			scope.Tasks = append(scope.Tasks, stage)
		}
	}
	scope.Memory = nil
	scope.indexProject(nil)
	if len(scope.Memory.Files) == 0 {
		return c
	}
	if !o.Brief || !o.OnDemand || c.Placement.Class == "network" && !c.Placement.Tools {
		return c
	}
	files := candidateFiles(scope)
	if len(payload(files)) < o.Context*2 {
		return c
	}
	data["file_map"] = scope.manifest(t.Prompt+" "+t.Criteria, 5000)
	if t.Kind == "work" {
		dependencies := map[string]string{}
		for _, id := range t.Depends {
			dependencies[id] = excerpt(j.task(id).Result, 1200)
		}
		data["dependencies"] = dependencies
	}
	delete(data, "previous_files")
	delete(data, "sources")
	data["excerpts"] = scope.extractFiles(t.Prompt+" "+t.Criteria, o.Context*2)
	c.System += "\nПереданы карта контрактов и фрагменты. Перед заменой файла прочти недостающие строки. Не считай фрагмент целым файлом."
	return scope.withInspection(c)
}

// A contiguous edit window with line numbers, or the full file on demand.
func delta(before, after string) string {
	a, b := strings.Split(before, "\n"), strings.Split(after, "\n")
	start := 0
	for start < len(a) && start < len(b) && a[start] == b[start] {
		start++
	}
	i, k := len(a), len(b)
	for i > start && k > start && a[i-1] == b[k-1] {
		i--
		k--
	}
	if i == start && k == start {
		return "Нет изменений"
	}
	return fmt.Sprintf("С строки %d заменено %d строк, новых %d\n%s", start+1, i-start, k-start, strings.Join(b[start:k], "\n"))
}
func (j Job) fileDigest(name string) string {
	if j.Memory != nil && j.Optimization.Incremental {
		if prior, ok := j.Memory.Base[name]; ok {
			return delta(prior, candidateFiles(j)[name])
		}
	}
	return candidateFiles(j)[name]
}
