package repo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Credentials are requested only after an explicit GitHub action. Run the
// configured helper outside the project. Its response is never logged,
// forwarded to the UI, included in prompts, or stored in project files.
func credential(ctx context.Context, login bool) (string, error) {
	dir, err := os.MkdirTemp("", "agentum-auth-")
	if err != nil {
		return "", err
	}
	defer os.Remove(dir)
	if login {
		cmd := command(ctx, dir, "credential-manager", "github", "login", "--browser")
		cmd.Env = append(cmd.Env, "GCM_INTERACTIVE=always")
		if cmd.Run() != nil {
			return "", errors.New("Вход не завершён. Проверьте Git Credential Manager или подключите GitHub CLI через gh auth login и gh auth setup-git")
		}
	}
	cmd := command(ctx, dir, "-c", "credential.interactive=false", "credential", "fill")
	cmd.Env = append(cmd.Env, "GIT_CEILING_DIRECTORIES="+filepath.Dir(dir))
	cmd.Stdin = strings.NewReader("protocol=https\nhost=github.com\n\n")
	var buf limited
	buf.limit = 16384
	cmd.Stdout = &buf
	if cmd.Run() == nil && !buf.overflow {
		for _, line := range strings.Split(buf.String(), "\n") {
			if token, ok := strings.CutPrefix(line, "password="); ok && strings.TrimSpace(token) != "" {
				return strings.TrimSpace(token), nil
			}
		}
	}
	return "", errors.New("В Git нет активного входа для github.com. Войдите через браузер или настройте помощник Git для HTTPS")
}

type api struct {
	token  string
	client *http.Client
}

func (a api) request(ctx context.Context, path string, body, out any) error {
	method := http.MethodGet
	var data io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		data = bytes.NewReader(b)
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://api.github.com"+path, data)
	if err != nil {
		return errors.New("Неверный запрос GitHub")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("User-Agent", "Agentum-Desktop")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := a.client.Do(req)
	if err != nil {
		return errors.New("Нет ответа от GitHub. Проверьте соединение и обновите список перед повтором")
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 200, 201:
		if json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(out) != nil {
			return errors.New("GitHub вернул неполные данные")
		}
		return nil
	case 401:
		return errors.New("GitHub отклонил вход. Переподключите аккаунт в Git")
	case 403, 429:
		return errors.New("GitHub ограничил доступ. Проверьте права аккаунта и лимиты API")
	case 404:
		return errors.New("Нет доступа к репозиторию или ветке. Проверьте origin и отправку ветки")
	case 422:
		return errors.New("GitHub отклонил запрос. Проверьте имя, ветки, наличие изменений и существующий PR")
	default:
		return fmt.Errorf("GitHub вернул HTTP %d", res.StatusCode)
	}
}

type Repository struct {
	Name    string `json:"full_name"`
	Private bool   `json:"private"`
	Default string `json:"default_branch"`
}
type Item struct {
	Number int       `json:"number"`
	Title  string    `json:"title"`
	Draft  bool      `json:"draft"`
	Pull   *struct{} `json:"pull_request,omitempty"`
}
type Dashboard struct {
	User    string       `json:"login"`
	Repos   []Repository `json:"repos,omitempty"`
	Current *Repository  `json:"current,omitempty"`
	Items   []Item       `json:"items,omitempty"`
	Note    string       `json:"note,omitempty"`
	Number  int          `json:"number,omitempty"`
}

func GitHub(ctx context.Context, dir string, s State, q Request) (Dashboard, error) {
	token, err := credential(ctx, q.Action == "login")
	if err != nil {
		return Dashboard{}, err
	}
	a := api{token: token, client: &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	return a.perform(ctx, dir, s, q)
}

func (a api) perform(ctx context.Context, dir string, s State, q Request) (Dashboard, error) {
	var d Dashboard
	if err := a.request(ctx, "/user", nil, &d); err != nil {
		return d, err
	}
	if d.User == "" {
		return d, errors.New("Не удалось определить аккаунт GitHub")
	}
	switch q.Action {
	case "login", "github":
		if err := a.request(ctx, "/user/repos?per_page=100&sort=pushed", nil, &d.Repos); err != nil {
			d.Note = err.Error()
		}
		if s.GitHub != "" {
			var current Repository
			path := "/repos/" + s.GitHub
			if err := a.request(ctx, path, nil, &current); err != nil {
				d.Note = err.Error()
				return d, nil
			}
			d.Current = &current
			if err := a.request(ctx, path+"/issues?state=open&per_page=50&sort=updated", nil, &d.Items); err != nil {
				d.Note = err.Error()
			}
		}
	case "draft":
		if s.GitHub == "" || s.Branch == "" || s.Head == "" || q.Branch == s.Branch || !validBranch(ctx, dir, q.Branch) || strings.TrimSpace(q.Message) == "" || len(q.Message) > 512 || len(q.Body) > 64000 {
			return d, errors.New("Нужны опубликованная ветка, другая базовая ветка и заголовок PR")
		}
		path := "/repos/" + s.GitHub
		var ref struct{ Object struct{ SHA string } }
		if err := a.request(ctx, path+"/git/ref/heads/"+(&url.URL{Path: s.Branch}).EscapedPath(), nil, &ref); err != nil {
			return d, err
		}
		if ref.Object.SHA != s.Head {
			return d, errors.New("Ветка GitHub отличается от локального коммита. Сначала синхронизируйте изменения")
		}
		payload := map[string]any{"title": strings.TrimSpace(q.Message), "body": q.Body, "head": s.Branch, "base": q.Branch, "draft": true}
		var pr Item
		if err := a.request(ctx, path+"/pulls", payload, &pr); err != nil {
			return d, err
		}
		d.Number = pr.Number
	case "private":
		id := Slug(q.Repo)
		owner, name, _ := strings.Cut(id, "/")
		if !s.Ready || s.Origin || id == "" || !strings.EqualFold(owner, d.User) {
			return d, errors.New("Проверьте владельца аккаунта и отсутствие origin")
		}
		var created Repository
		if err := a.request(ctx, "/user/repos", map[string]any{"name": name, "private": true}, &created); err != nil {
			return d, err
		}
		if !created.Private || !strings.EqualFold(id, created.Name) {
			return d, errors.New("Проверьте созданный репозиторий на GitHub перед подключением")
		}
		q.Action = "link"
		if err := Apply(ctx, dir, s, q); err != nil {
			return d, fmt.Errorf("Репозиторий %s создан. Подключите origin вручную", id)
		}
		d.Current = &created
	default:
		return d, errors.New("Неизвестное действие GitHub")
	}
	return d, nil
}
