package automation

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"agentum/internal/foundation"
)

// Only explicitly selected regular files enter a prompt. No traversal through
// links, SCM metadata, configuration secrets, devices or generated directories.
func safeName(p string) bool {
	if p == ".gitignore" {
		return true
	}
	if len(p) > 200 || !fs.ValidPath(p) || !filepath.IsLocal(p) || strings.ContainsAny(p, "\\:\x00\r\n") || strings.Contains(p, "..") {
		return false
	}
	for _, part := range strings.Split(strings.ToLower(p), "/") {
		if strings.HasPrefix(part, ".") || strings.Trim(part, " .") != part || strings.Contains(part, "secret") || strings.Contains(part, "credential") {
			return false
		}
		switch part {
		case "node_modules", "vendor", "build", "target", "settings.json", "network.json", "roles.json", "projects.json", "dist", "bin", "obj", "__pycache__", "keys.json", "keystore.json", "tokens.json", "auth.json", "permissions.json", "kubeconfig":
			return false
		}
		if strings.HasSuffix(part, "-node.txt") || strings.HasSuffix(part, "-client.txt") || strings.Contains(part, "password") {
			return false
		}
	}
	switch strings.ToLower(path.Ext(p)) {
	case ".go", ".js", ".mjs", ".cjs", ".mts", ".cts", ".ts", ".tsx", ".jsx", ".html", ".css", ".md", ".txt", ".py", ".rs", ".json", ".toml", ".sql", ".java", ".cs", ".vue", ".yaml", ".yml", ".mod", ".sum":
		return true
	}
	return p == "VERSION"
}

func read(root *os.Root, p string) (Source, error) {
	if !safeName(p) {
		return Source{}, denied
	}
	for cur := p; cur != "."; cur = path.Dir(cur) {
		info, err := root.Lstat(cur)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return Source{}, foundation.ErrSource
		}
		if cur == p && (!info.Mode().IsRegular() || info.Size() > MaxFileBytes) {
			return Source{}, foundation.ErrSource
		}
	}
	f, err := root.Open(p)
	if err != nil {
		return Source{}, foundation.ErrSource
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil || len(b) > MaxFileBytes || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return Source{}, foundation.ErrSource
	}
	return Source{Path: p, Hash: checksum(b), Text: string(b)}, nil
}
func snapshot(dir string, paths []string) ([]Source, error) {
	if len(paths) > 24 {
		return nil, invalid
	}
	if len(paths) == 0 {
		return nil, nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	seen := map[string]bool{}
	var out []Source
	n := 0
	for _, p := range paths {
		if seen[strings.ToLower(p)] {
			return nil, invalid
		}
		seen[strings.ToLower(p)] = true
		s, err := read(root, p)
		if err != nil {
			return nil, err
		}
		n += len(s.Text)
		if n > 96<<10 {
			return nil, invalid
		}
		out = append(out, s)
	}
	return out, nil
}
func sourceMatches(dir string, j Job) bool {
	current, err := snapshot(dir, j.Spec.Paths)
	if err != nil || len(current) != len(j.Sources) {
		return false
	}
	for i, s := range current {
		if s.Hash != j.Sources[i].Hash {
			return false
		}
	}
	return true
}
func verifyFile(p, s string) error {
	if !safeName(p) {
		return badAnswer("Запрещён путь или тип файла %q", excerpt(p, 200))
	}
	if len(s) > MaxFileBytes || strings.TrimSpace(s) == "" || !utf8.ValidString(s) {
		return badAnswer("Файл %q должен содержать непустой текст UTF-8 до 256 КиБ. Получено %d байт", p, len(s))
	}
	switch strings.ToLower(path.Ext(p)) {
	case ".go":
		if _, err := parser.ParseFile(token.NewFileSet(), p, s, parser.AllErrors); err != nil {
			return badAnswer("Синтаксическая ошибка Go в %q", p)
		}
	case ".json":
		if !json.Valid([]byte(s)) {
			return badAnswer("Некорректный JSON внутри файла %q", p)
		}
	}
	return nil
}
func changes(j Job) []Change {
	var all []Change
	for _, t := range j.Tasks {
		if t.State == "done" || t.Kind == "work" {
			all = append(all, t.Changes...)
		}
	}
	return all
}
func checkChanges(j Job, updates []Change) error {
	owners := map[string]bool{}
	for _, f := range append(changes(j), updates...) {
		key := strings.ToLower(f.Path)
		if owners[key] {
			return badAnswer("Файл %q указан повторно", f.Path)
		}
		if err := verifyFile(f.Path, f.Content); err != nil {
			return err
		}
		for _, s := range j.Sources {
			if strings.EqualFold(s.Path, f.Path) && s.Path != f.Path {
				return badAnswer("Регистр пути %q отличается от исходного %q", f.Path, s.Path)
			}
		}
		for parent := path.Dir(key); parent != "."; parent = path.Dir(parent) {
			if owners[parent] {
				return badAnswer("Файл %q мешает создать %q", parent, f.Path)
			}
		}
		for old := range owners {
			if strings.HasPrefix(old, key+"/") {
				return badAnswer("Путь %q уже используется как каталог", f.Path)
			}
		}
		owners[key] = true
	}
	return nil
}

// Export never merges into a dirty project. Each job yields an immutable
// candidate archive with changed files and an independent verification log.
func archiveJob(j Job) ([]byte, error) {
	if j.State != "completed" || j.Spec.Mode != Developer {
		return nil, conflict
	}
	return zipSnapshot(j, false)
}

func zipSnapshot(j Job, draft bool) ([]byte, error) {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	put := func(p, s string) error {
		f, err := w.Create(p)
		if err != nil {
			return err
		}
		_, err = io.WriteString(f, s)
		return err
	}
	merged := candidateFiles(j)
	for _, name := range exportNames(merged) {
		if err := put("candidate/"+name, merged[name]); err != nil {
			return nil, err
		}
	}
	var report strings.Builder
	if draft {
		fmt.Fprintf(&report, "# Черновик Agentum · версия %d\n\nПриёмка не завершена. Файлы могут быть неполными.\n\n", j.Version)
	}
	fmt.Fprintf(&report, "# %s\n\n%s\n\n%s\n", j.Spec.Goal, j.Summary, j.Report)
	for _, t := range j.Tasks {
		if t.Kind == "work" || t.Kind == "repair" || t.Kind == "verify" && t.State == "done" {
			fmt.Fprintf(&report, "\n## %s\n\n%s\n", t.ID, t.Result)
		}
		if t.Kind == "review" {
			fmt.Fprintf(&report, "\n## Проверки перед приёмкой\n\n%s\n", t.Prompt)
		}
	}
	if err := put("REPORT.md", report.String()); err != nil {
		return nil, err
	}
	for _, s := range j.Sources {
		if err := put("base/"+s.Path, s.Text); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Check the staged subset in memory. Never run callbacks from the project.
func checkCandidate(ctx context.Context, j Job) (string, error) {
	files := candidateFiles(j)
	if j.Spec.Pipeline == "onboarding" {
		return inspectSources(ctx, files), nil
	}
	before := map[string]string{}
	for _, s := range j.Sources {
		before[s.Path] = s.Text
	}
	for p, body := range files {
		if _, ok := before[p]; !ok || before[p] != body {
			if err := verifyFile(p, body); err != nil {
				return "Ошибка синтаксиса или недопустимый файл " + p, err
			}
		}
		for parent := path.Dir(p); parent != "."; parent = path.Dir(parent) {
			if _, ok := files[parent]; ok {
				return "Конфликт имён в проекте", invalid
			}
		}
	}
	check := inspectSources(ctx, files)
	if j.Spec.Pipeline == "maintenance" {
		prior, after := contracts(before), contracts(files)
		var changed []string
		for name, signature := range prior {
			if after[name] != signature {
				changed = append(changed, name)
			}
		}
		sort.Strings(changed)
		if len(changed) > 0 {
			check += "\nВозможная регрессия. Изменены или удалены публичные функции или тесты Go: " + strings.Join(changed, ", ")
		}
	}
	return check + "\nКоманды проекта и тесты не запускались.", nil
}

// Compare the declared Go API of the selected subset without loading imports,
// resolving dependencies or executing any project files.
func contracts(files map[string]string) map[string]string {
	out := map[string]string{}
	for name, src := range files {
		if !strings.HasSuffix(name, ".go") {
			continue
		}
		fs := token.NewFileSet()
		unit, err := parser.ParseFile(fs, name, src, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		for _, decl := range unit.Decls {
			f, ok := decl.(*ast.FuncDecl)
			if !ok || !f.Name.IsExported() {
				continue
			}
			var receiver, sig bytes.Buffer
			if f.Recv != nil && len(f.Recv.List) > 0 {
				_ = format.Node(&receiver, fs, f.Recv.List[0].Type)
			}
			_ = format.Node(&sig, fs, f.Type)
			out[path.Dir(name)+"/"+unit.Name.Name+"."+receiver.String()+"."+f.Name.Name] = sig.String()
		}
	}
	return out
}
func inspectSources(ctx context.Context, files map[string]string) string {
	var text strings.Builder
	for name, body := range files {
		if ctx.Err() != nil {
			break
		}
		fmt.Fprintf(&text, "%s (%d B)", name, len(body))
		if strings.HasSuffix(name, ".go") {
			f, err := parser.ParseFile(token.NewFileSet(), name, body, parser.ParseComments)
			if err != nil {
				fmt.Fprint(&text, " — ошибка разбора")
			} else {
				fmt.Fprintf(&text, " · package %s · %d объявлений", f.Name, len(f.Decls))
				for _, im := range f.Imports {
					fmt.Fprintf(&text, " %s", im.Path.Value)
				}
			}
		}
		text.WriteString("\n")
	}
	return text.String()
}
