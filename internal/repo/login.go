package repo

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// Never surface raw CLI diagnostics, since helpers may include secrets.
func loginError(ctx context.Context, detail string) error {
	d := strings.ToLower(detail)
	switch {
	case ctx.Err() != nil, strings.Contains(d, "expired_token"), strings.Contains(d, "timeout"):
		return errors.New("Время входа в GitHub истекло. Повторите вход и подтвердите его в браузере")
	case strings.Contains(d, "cancel"), strings.Contains(d, "access_denied"), strings.Contains(d, "denied by"):
		return errors.New("Вход в GitHub отменён или отклонён")
	case strings.Contains(d, "x509"), strings.Contains(d, "certificate"):
		return errors.New("Не удалось проверить сертификат GitHub. Проверьте часы и настройки сети")
	case strings.Contains(d, "resolve host"), strings.Contains(d, "no such host"), strings.Contains(d, "connection refused"), strings.Contains(d, "network is unreachable"):
		return errors.New("Нет соединения с GitHub. Проверьте сеть и DNS на этом компьютере")
	case strings.Contains(d, "not a git command"), strings.Contains(d, "command not found"):
		return errors.New("Git Credential Manager не найден. Установите его или подключите GitHub CLI через gh auth login и gh auth setup-git")
	default:
		return errors.New("GitHub не подтвердил вход. Проверьте gh auth status --hostname github.com или настройки Git Credential Manager")
	}
}

// Desktop bundles GCM privately. Never add its entire Git distribution to PATH.
func desktopManager(ctx context.Context) string {
	roots := []string{"/Applications"}
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		roots = append(roots, filepath.Join(home, "Applications"))
	}
	for _, root := range roots {
		app := filepath.Join(root, "GitHub Desktop.app")
		helper := filepath.Join(app, "Contents/Resources/app/git/libexec/git-core/git-credential-manager")
		if _, err := exec.LookPath(helper); err != nil {
			continue
		}
		verify := func(path, id string) bool {
			req := `anchor apple generic and identifier "` + id + `" and certificate leaf[subject.OU] = "VEKTX9H2N7"`
			return exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--strict", "-R="+req, path).Run() == nil
		}
		if verify(app, "com.github.GitHubClient") && verify(helper, "git-credential-manager") {
			return helper
		}
	}
	return ""
}

func browserLogin(ctx context.Context, dir string) error {
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		if command(ctx, dir, "--version").Run() != nil {
			return errors.New("На Mac не запускается Git. Проверьте git --version в Терминале и при необходимости установите инструменты через xcode-select --install")
		}
		if command(ctx, dir, "credential-manager", "--version").Run() != nil {
			if gh, err := exec.LookPath(repoTool("gh")); err == nil {
				return cliLogin(ctx, dir, gh, showDeviceCode)
			}
			helper := desktopManager(ctx)
			if helper == "" {
				return errors.New("Не найден доступный Git Credential Manager, в том числе в GitHub Desktop, или GitHub CLI. Если установлен Homebrew, выполните brew install gh и повторите вход")
			}
			cmd = exec.CommandContext(ctx, helper, "github", "login", "--browser")
			setRepoEnv(cmd, dir)
		}
	}
	if cmd == nil {
		cmd = command(ctx, dir, "credential-manager", "github", "login", "--browser")
	}
	cmd.Env = append(cmd.Env, "GCM_INTERACTIVE=always")
	diagnostic := &limited{limit: 8192}
	cmd.Stderr = diagnostic
	if cmd.Run() != nil {
		return loginError(ctx, diagnostic.String())
	}
	return nil
}

// gh with non-terminal streams prints a device prompt and waits. Only accept
// its short user code. No access token, CLI output or URLs go to the web UI.
var devicePrompt = regexp.MustCompile(`(?i:one-time code:)[ \t]*([A-Z0-9]{4}-[A-Z0-9]{4})[ \t]*\r?\n`)

type loginOutput struct {
	limited
	prompt func(string) error
	err    error
}

func (out *loginOutput) Write(p []byte) (int, error) {
	n, err := out.limited.Write(p)
	if out.prompt != nil {
		if match := devicePrompt.FindStringSubmatch(out.String()); match != nil {
			out.err = out.prompt(match[1])
			out.prompt = nil
		} else if out.overflow || strings.Contains(out.String(), "https://github.com/login/device") {
			// A changed CLI prompt must not leave the user waiting for a code.
			out.err = out.prompt("")
			out.prompt = nil
		}
	}
	return n, err
}

func cliLogin(ctx context.Context, dir, gh string, prompt func(context.Context, string) error) error {
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(child, gh, "auth", "login", "--hostname", "github.com", "--git-protocol", "https", "--web")
	setRepoEnv(cmd, dir)
	out := &loginOutput{limited: limited{limit: 16384}, prompt: func(code string) error {
		err := prompt(child, code)
		if err != nil {
			cancel()
		}
		return err
	}}
	cmd.Stdout, cmd.Stderr = out, out
	err := cmd.Run()
	if out.err != nil {
		return out.err
	}
	if err != nil {
		return loginError(ctx, out.String())
	}
	return nil
}

func showDeviceCode(ctx context.Context, code string) error {
	if code == "" {
		return errors.New("Не удалось прочитать одноразовый код GitHub CLI. В Терминале выполните gh auth login --web и нажмите «Использовать вход Git»")
	}
	// Feed only the validated short code to the native dialog over stdin.
	// Never follow a browser URL supplied by a helper.
	dialog := exec.CommandContext(ctx, "/usr/bin/osascript", "-")
	dialog.Stdin = strings.NewReader(`set reply to display dialog "Скопируйте одноразовый код и введите его только на github.com/login/device. Не передавайте код другим людям." default answer "` + code + `" buttons {"Отмена", "Открыть GitHub"} default button 2 cancel button 1 with title "Agentum · Вход в GitHub" giving up after 300
if gave up of reply then error number -128`)
	if dialog.Run() != nil {
		return errors.New("Диалог входа GitHub закрыт или недоступен. Можно войти из Терминала через gh auth login --web и нажать «Использовать вход Git»")
	}
	if exec.CommandContext(ctx, "/usr/bin/open", "https://github.com/login/device").Run() != nil {
		return errors.New("Не удалось открыть браузер на Mac. Повторите вход через gh auth login --web в Терминале")
	}
	return nil
}
