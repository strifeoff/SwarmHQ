// Package repo drives a single, explicitly selected local project. No shell
// strings, personal tokens or arbitrary remote URLs cross the desktop API.
package repo

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

type File struct {
	Path      string `json:"path"`
	Index     string `json:"index"`
	Work      string `json:"work"`
	Conflict  bool   `json:"conflict"`
	Protected bool   `json:"protected"`
}

type State struct {
	Project  string   `json:"project"`
	Ready    bool     `json:"ready"`
	Branch   string   `json:"branch"`
	Head     string   `json:"head"`
	Upstream string   `json:"upstream"`
	Ahead    int      `json:"ahead"`
	Behind   int      `json:"behind"`
	Origin   bool     `json:"origin"`
	GitHub   string   `json:"github"`
	Branches []string `json:"branches"`
	Files    []File   `json:"files"`
	Version  string   `json:"version"`
}

type Request struct {
	Action  string `json:"action"`
	Version string `json:"version"`
	Path    string `json:"path"`
	Parent  string `json:"parent"`
	Staged  bool   `json:"staged"`
	Branch  string `json:"branch"`
	Repo    string `json:"repo"`
	Message string `json:"message"`
	Body    string `json:"body"`
}

type limited struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (b *limited) String() string { return b.buf.String() }

func (b *limited) Write(p []byte) (int, error) {
	n := len(p)
	if n > b.limit-b.buf.Len() {
		p = p[:b.limit-b.buf.Len()]
		b.overflow = true
	}
	b.buf.Write(p)
	return n, nil
}

// Finder does not source the user's shell profile. Only extend PATH for
// repository commands, never for model-generated commands or the whole app.
const macBins = "/opt/homebrew/bin:/usr/local/bin"

func repoTool(name string) string {
	if runtime.GOOS == "darwin" {
		for _, bin := range strings.Split(macBins, ":") {
			path := filepath.Join(bin, name)
			if f, err := os.Stat(path); err == nil && f.Mode().IsRegular() && f.Mode().Perm()&0111 != 0 {
				return path
			}
		}
	}
	return name
}

// Git evaluates ! helpers with a shell. Quote the full executable path as one word.
func desktopHelperConfig(path string) string {
	return "credential.https://github.com.helper=!'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

func command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	prefix := []string{"--no-pager", "--no-optional-locks", "--literal-pathspecs", "-c", "core.fsmonitor=false", "-c", "core.quotePath=false", "-c", "color.ui=false", "-c", "http.followRedirects=false"}
	// Supplement existing helpers just for github.com. No global git config
	// changes, including when a user only wants to clone a public repository.
	if runtime.GOOS == "darwin" && len(args) > 0 && (args[0] == "-c" || args[0] == "clone" || args[0] == "fetch" || args[0] == "pull" || args[0] == "push") {
		if _, err := exec.LookPath(repoTool("gh")); err == nil {
			prefix = append(prefix, "-c", "credential.https://github.com.helper=!gh auth git-credential")
		} else if helper := desktopManager(ctx); helper != "" {
			prefix = append(prefix, "-c", desktopHelperConfig(helper))
		}
	}
	cmd := exec.CommandContext(ctx, repoTool("git"), append(prefix, args...)...)
	setRepoEnv(cmd, dir)
	return cmd
}

func setRepoEnv(cmd *exec.Cmd, dir string) {
	cmd.Dir = dir
	cmd.WaitDelay = 2 * time.Second
	// The GUI is a separate Git client. Inherited repository overrides could
	// otherwise direct changes to an unrelated index or work tree.
	for _, line := range os.Environ() {
		k, _, _ := strings.Cut(line, "=")
		k = strings.ToUpper(k)
		if strings.HasPrefix(k, "GIT_") || strings.HasPrefix(k, "GCM_") || runtime.GOOS == "darwin" && (k == "GH_TOKEN" || k == "GITHUB_TOKEN" || k == "GH_DEBUG") {
			continue
		}
		cmd.Env = append(cmd.Env, line)
	}
	cmd.Env = append(cmd.Env, "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never", "GIT_ALLOW_PROTOCOL=https:ssh")
	if runtime.GOOS == "darwin" {
		cmd.Env = append(cmd.Env, "PATH="+macBins+":"+os.Getenv("PATH"), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1")
	}
	hideConsole(cmd)
}

func run(ctx context.Context, dir string, maxBytes int, args ...string) (string, error) {
	cmd := command(ctx, dir, args...)
	out, diagnostic := &limited{limit: maxBytes}, &limited{limit: 8192}
	cmd.Stdout, cmd.Stderr = out, diagnostic
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", errors.New("Git не завершил операцию вовремя. Обновите состояние проекта")
		}
		// stderr may contain credentials, paths, hook output or a remote response.
		detail := strings.ToLower(diagnostic.String())
		for _, pair := range [][2]string{
			{"identity unknown", "Укажите user.name и user.email в Git для этого проекта"},
			{"dubious ownership", "Проверьте владельца папки проекта в Git"},
			{"non-fast-forward", "Удалённая ветка изменилась. Получите изменения и проверьте историю"},
			{"fetch first", "Сначала получите изменения из origin"},
			{"fast-forward", "Истории разошлись. Разрешите расхождение вручную"},
			{"already exists", "Ветка или папка с таким именем уже существует"},
			{"already used by worktree", "Ветка занята в другой рабочей копии"},
			{"index.lock", "Индекс занят другим процессом Git"},
			{"repository not found", "Репозиторий не найден или недоступен этому аккаунту"},
			{"authentication", "Git не прошёл авторизацию. Проверьте подключение к GitHub"},
			{"could not read username", "Войдите в GitHub через раздел «GitHub»"},
			{"resolve host", "Проверьте подключение к GitHub и DNS"},
		} {
			if strings.Contains(detail, pair[0]) {
				return "", errors.New(pair[1])
			}
		}
		return "", fmt.Errorf("Не удалось выполнить git %s. Проверьте состояние проекта и права в Git", args[0])
	}
	if out.overflow {
		return "", errors.New("Слишком большой объём данных для просмотра. Откройте через Git")
	}
	return out.String(), nil
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := run(ctx, dir, 4<<20, args...)
	return strings.TrimRight(out, "\r\n"), err
}

var slugPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}/[a-zA-Z0-9_.-]{1,100}$`)

func Slug(input string) string {
	s := strings.TrimSuffix(strings.TrimSpace(input), "/")
	for _, prefix := range []string{"https://github.com/", "git@github.com:", "ssh://git@github.com/"} {
		if rest, ok := strings.CutPrefix(s, prefix); ok {
			s = rest
			break
		}
	}
	s = strings.TrimSuffix(s, ".git")
	_, name, _ := strings.Cut(s, "/")
	if !slugPattern.MatchString(s) || name == "." || name == ".." {
		return ""
	}
	return s
}

func remoteSlug(s string) string {
	if !strings.HasPrefix(s, "https://github.com/") && !strings.HasPrefix(s, "git@github.com:") && !strings.HasPrefix(s, "ssh://git@github.com/") {
		return ""
	}
	return Slug(s)
}

func protected(path string) bool {
	for _, part := range strings.Split(strings.ToLower(path), "/") {
		switch part {
		case ".agentum", "secrets.env", ".env", "id_rsa", "id_ed25519", "id_ecdsa", ".git-credentials":
			return true
		}
		if strings.HasPrefix(part, ".agentum-") || strings.HasSuffix(part, ".pem") || strings.HasSuffix(part, ".key") || strings.HasPrefix(part, ".env.") && part != ".env.example" && part != ".env.sample" {
			return true
		}
	}
	return false
}

// --no-renames represents both sides of a rename independently. NUL records
// preserve tabs, newlines and Cyrillic file names without C-style unquoting.
func parse(raw string, s *State) error {
	for _, r := range strings.Split(raw, "\x00") {
		if r == "" {
			continue
		}
		switch r[0] {
		case '#':
			k, v, _ := strings.Cut(r[2:], " ")
			switch k {
			case "branch.head":
				if v != "(detached)" {
					s.Branch = v
				}
			case "branch.oid":
				if v != "(initial)" {
					s.Head = v
				}
			case "branch.upstream":
				s.Upstream = v
			case "branch.ab":
				var minus int
				fmt.Sscanf(v, "%d %d", &s.Ahead, &minus)
				s.Behind = -minus
			}
		case '?', '1', 'u':
			f := File{}
			if r[0] == '?' {
				f.Path = r[2:]
				f.Work = "?"
				// App state is not a user change. Keep tracked files visible.
				if strings.HasPrefix(f.Path, ".agentum/") || strings.HasPrefix(f.Path, ".agentum-dev/") {
					continue
				}
			} else {
				n := 9
				if r[0] == 'u' {
					n = 11
					f.Conflict = true
				}
				parts := strings.SplitN(r, " ", n)
				if len(parts) != n || len(parts[1]) != 2 {
					return errors.New("Не удалось разобрать результат git status")
				}
				f.Path = parts[n-1]
				f.Index = strings.Trim(parts[1][:1], ".")
				f.Work = strings.Trim(parts[1][1:], ".")
			}
			if !utf8.ValidString(f.Path) || !filepath.IsLocal(f.Path) {
				return errors.New("В проекте есть путь, который нельзя отобразить")
			}
			f.Protected = protected(f.Path)
			s.Files = append(s.Files, f)
		}
	}
	return nil
}

func Status(ctx context.Context, dir string) (State, error) {
	return status(ctx, dir, true)
}

// Preview rechecks the filename against the live status. It does not need
// the list of branches or remote configuration for every file selection.
func Preview(ctx context.Context, dir string, q Request) (string, error) {
	s, err := status(ctx, dir, false)
	if err != nil {
		return "", err
	}
	return Diff(ctx, dir, s, q)
}

func status(ctx context.Context, dir string, full bool) (State, error) {
	s := State{Files: []File{}, Branches: []string{}}
	if _, err := exec.LookPath(repoTool("git")); err != nil {
		return s, errors.New("Установите Git и перезапустите Agentum")
	}
	if dir == "" {
		return s, nil
	}
	s.Project = filepath.Base(dir)
	if _, err := os.Lstat(filepath.Join(dir, ".git")); os.IsNotExist(err) {
		return s, nil
	}
	top, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return s, err
	}
	here, e1 := os.Stat(dir)
	root, e2 := os.Stat(top)
	if e1 != nil || e2 != nil || !os.SameFile(here, root) {
		return s, errors.New("Выберите корневую папку репозитория")
	}
	raw, err := git(ctx, dir, "status", "--branch", "--porcelain=v2", "--no-renames", "--untracked-files=all", "-z")
	if err != nil {
		return s, err
	}
	if err = parse(raw, &s); err != nil {
		return s, err
	}
	if !full {
		return s, nil
	}
	refs, err := git(ctx, dir, "for-each-ref", "--format=%(refname:strip=2)", "refs/heads/")
	if err != nil {
		return s, err
	}
	if refs != "" {
		s.Branches = strings.Split(refs, "\n")
	}
	names, err := git(ctx, dir, "remote")
	if err != nil {
		return s, err
	}
	var fetch, push string
	for _, name := range strings.Split(names, "\n") {
		if name != "origin" {
			continue
		}
		s.Origin = true
		fetch, err = git(ctx, dir, "remote", "get-url", "--all", "origin")
		if err != nil {
			return s, err
		}
		push, err = git(ctx, dir, "remote", "get-url", "--push", "--all", "origin")
		if err != nil {
			return s, err
		}
		if id := remoteSlug(fetch); id != "" && strings.EqualFold(id, remoteSlug(push)) {
			s.GitHub = id
		}
	}
	s.Ready = true
	s.Version = fmt.Sprintf("%x", sha256.Sum256([]byte(raw+"\x00"+fetch+"\x00"+push)))
	return s, nil
}

func (s State) file(path string) (File, error) {
	for _, f := range s.Files {
		if f.Path == path {
			return f, nil
		}
	}
	return File{}, errors.New("Файл больше не входит в список изменений")
}

func Diff(ctx context.Context, dir string, s State, q Request) (string, error) {
	f, err := s.file(q.Path)
	if err != nil {
		return "", err
	}
	if f.Protected {
		return "", errors.New("Содержимое файла со служебными данными скрыто")
	}
	const limit = 384 << 10
	if f.Work == "?" && !q.Staged {
		root, e := os.OpenRoot(dir)
		if e != nil {
			return "", e
		}
		defer root.Close()
		info, e := root.Lstat(f.Path)
		if e != nil || !info.Mode().IsRegular() || info.Size() > limit {
			return "", errors.New("Предпросмотр доступен для обычных текстовых файлов до 384 КиБ")
		}
		file, e := root.Open(f.Path)
		if e != nil {
			return "", e
		}
		defer file.Close()
		b, e := io.ReadAll(io.LimitReader(file, limit+1))
		if e != nil || len(b) > limit || bytes.IndexByte(b, 0) >= 0 || !utf8.Valid(b) {
			return "", errors.New("Двоичный файл или слишком большой текст")
		}
		return "+ " + strings.ReplaceAll(strings.TrimSuffix(string(b), "\n"), "\n", "+ "), nil
	}
	args := []string{"diff", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames"}
	if q.Staged {
		args = append(args, "--cached")
	}
	return run(ctx, dir, limit, append(args, "--", f.Path)...)
}

func validBranch(ctx context.Context, dir, branch string) bool {
	if branch == "" || len(branch) > 220 || strings.HasPrefix(branch, "-") || strings.Contains(branch, "@{") || branch == "HEAD" {
		return false
	}
	out, err := git(ctx, dir, "check-ref-format", "--branch", branch)
	return err == nil && out == branch
}

func Apply(ctx context.Context, dir string, s State, q Request) error {
	if dir == "" {
		return errors.New("Сначала выберите папку проекта")
	}
	if !s.Ready {
		if q.Action != "init" {
			return errors.New("В папке пока нет репозитория Git")
		}
		if _, err := git(ctx, dir, "rev-parse", "--show-toplevel"); err == nil {
			return errors.New("Выбрана вложенная папка. Откройте корень существующего репозитория")
		}
		_, err := git(ctx, dir, "init", "-b", "main")
		return err
	}
	if q.Version != s.Version {
		return errors.New("Проект изменился. Обновите список перед операцией")
	}
	var args []string
	switch q.Action {
	case "stage", "unstage":
		f, err := s.file(q.Path)
		if err != nil {
			return err
		}
		if f.Conflict {
			return errors.New("Сначала разрешите конфликт в Git")
		}
		if q.Action == "stage" {
			if f.Protected {
				return errors.New("Служебные файлы и ключи нельзя добавлять через панель")
			}
			args = []string{"add", "--", f.Path}
		} else if s.Head == "" {
			args = []string{"rm", "--cached", "--", f.Path}
		} else {
			args = []string{"restore", "--staged", "--", f.Path}
		}
	case "commit":
		staged := false
		for _, f := range s.Files {
			if f.Conflict {
				return errors.New("Сначала разрешите конфликты в Git")
			}
			if f.Index != "" {
				if f.Protected && f.Index != "D" {
					return errors.New("Уберите из индекса служебные данные и ключи")
				}
				staged = true
			}
		}
		if !staged || strings.TrimSpace(q.Message) == "" || len(q.Message) > 4096 {
			return errors.New("Выберите файлы и заполните сообщение коммита")
		}
		args = []string{"commit", "-m", strings.TrimSpace(q.Message)}
	case "create", "switch":
		if !validBranch(ctx, dir, q.Branch) {
			return errors.New("Проверьте имя ветки")
		}
		if q.Action == "create" {
			args = []string{"switch", "-c", q.Branch}
		} else {
			if len(s.Files) != 0 {
				return errors.New("Перед переключением завершите локальные изменения")
			}
			args = []string{"switch", "--no-guess", q.Branch}
		}
	case "link":
		id := Slug(q.Repo)
		if s.Origin || id == "" {
			return errors.New("Проверьте адрес github.com и наличие origin")
		}
		args = []string{"remote", "add", "origin", "https://github.com/" + id + ".git"}
	case "fetch", "pull", "push":
		if s.GitHub == "" {
			return errors.New("Нужен один origin на github.com без учётных данных и отдельного адреса отправки")
		}
		if q.Action == "fetch" {
			args = []string{"fetch", "--no-prune", "--no-recurse-submodules", "origin"}
			break
		}
		if s.Branch == "" || !validBranch(ctx, dir, s.Branch) {
			return errors.New("Выберите локальную ветку")
		}
		ref := "refs/heads/" + s.Branch
		if q.Action == "pull" {
			if len(s.Files) > 0 {
				return errors.New("Перед обновлением завершите локальные изменения")
			}
			args = []string{"pull", "--ff-only", "--no-rebase", "--no-recurse-submodules", "origin", ref}
		} else {
			if s.Head == "" {
				return errors.New("Сначала создайте коммит")
			}
			args = []string{"push", "--no-follow-tags", "--recurse-submodules=no", "--set-upstream", "origin", ref + ":" + ref}
		}
	default:
		return errors.New("Неизвестная операция Git")
	}
	_, err := git(ctx, dir, args...)
	return err
}

// Copy creates a new project in an explicitly selected parent folder.
func Copy(ctx context.Context, dir, parent string, s State, q Request) (string, error) {
	if !filepath.IsAbs(parent) {
		return "", errors.New("Выберите родительскую папку")
	}
	id := Slug(q.Repo)
	var leaf string
	if q.Action == "clone" && id != "" {
		_, leaf, _ = strings.Cut(id, "/")
	} else if q.Action == "worktree" && s.Ready && s.Head != "" && s.Version == q.Version && validBranch(ctx, dir, q.Branch) {
		leaf = filepath.Base(dir) + "-" + strings.ReplaceAll(q.Branch, "/", "-")
	} else {
		return "", errors.New("Проверьте адрес репозитория, ветку и состояние проекта")
	}
	if !filepath.IsLocal(leaf) || strings.ContainsAny(leaf, `/\`) {
		return "", errors.New("Недопустимое имя папки")
	}
	dest := filepath.Join(parent, leaf)
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		return "", errors.New("Папка уже существует. Выберите другой каталог")
	}
	if q.Action == "clone" {
		_, err := git(ctx, parent, "clone", "--", "https://github.com/"+id+".git", dest)
		return dest, err
	}
	if rel, err := filepath.Rel(dir, dest); err == nil && filepath.IsLocal(rel) {
		return "", errors.New("Выберите каталог за пределами текущего проекта")
	}
	_, err := git(ctx, dir, "worktree", "add", "-b", q.Branch, "--", dest, "HEAD")
	return dest, err
}
