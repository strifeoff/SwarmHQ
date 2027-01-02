package uiserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"agentum/internal/core"
	"agentum/internal/devloop"
	"agentum/internal/tools/web"
)

var hideRoleWindow = func(*exec.Cmd) {}

type sshTarget struct {
	Host, User, Key string
	Port            int
}

type roleAccess struct {
	Screen       *screenOptions `json:",omitempty"`
	Web, Desktop bool           `json:",omitempty"`
	SSH          *sshTarget
	Image        string
}

type roleTool struct {
	name, help, parameter string
	run                   func(context.Context, string) (string, error)
}

func (t roleTool) Name() string        { return t.name }
func (t roleTool) Description() string { return t.help }
func (t roleTool) Parameters() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{t.parameter: map[string]string{"type": "string"}}, "required": []string{t.parameter}, "additionalProperties": false}
}
func (t roleTool) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var fields map[string]string
	if json.Unmarshal(args, &fields) != nil || len(fields) != 1 {
		return "", errors.New("укажите только " + t.parameter)
	}
	value := fields[t.parameter]
	if strings.TrimSpace(value) == "" || len(value) > 16384 || strings.ContainsRune(value, 0) {
		return "", errors.New("проверьте " + t.parameter + " (до 16 КиБ)")
	}
	return t.run(ctx, value)
}

var hostName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9._-]{0,252}$")
var userName = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,63}$")

func (s sshTarget) args() ([]string, error) {
	if (!hostName.MatchString(s.Host) && net.ParseIP(s.Host) == nil) || !userName.MatchString(s.User) || s.Port < 1 || s.Port > 65535 {
		return nil, errors.New("проверьте сервер, порт и пользователя SSH")
	}
	args := []string{"-F", "none", "-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "ClearAllForwardings=yes", "-o", "ForwardAgent=no", "-o", "ConnectTimeout=12", "-o", "ServerAliveInterval=20", "-o", "ServerAliveCountMax=2", "-p", strconv.Itoa(s.Port)}
	if s.Key != "" {
		if !userName.MatchString(s.Key) || !filepath.IsLocal(s.Key) {
			return nil, errors.New("укажите только имя ключа из ~/.ssh")
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		args = append(args, "-i", filepath.Join(home, ".ssh", s.Key), "-o", "IdentitiesOnly=yes")
	}
	return append(args, "-l", s.User, "--", s.Host, "sh -s"), nil
}

type boundedOutput struct {
	data      bytes.Buffer
	truncated bool
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	n := min(len(p), 16384-b.data.Len())
	b.data.Write(p[:n])
	b.truncated = b.truncated || n < len(p)
	return len(p), nil
}

func runSSH(ctx context.Context, args []string, command string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", args...)
	hideRoleWindow(cmd)
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = roleEnv("SSH_AUTH_SOCK")
	cmd.Stdin = strings.NewReader(command + "\n")
	var out boundedOutput
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", errors.New("SSH прерван. Перед повтором проверьте состояние на сервере")
	}
	if cmd.ProcessState == nil {
		return "", errors.New("не удалось запустить системный OpenSSH")
	}
	body := devloop.CleanToolOutput(out.data.String())
	if out.truncated {
		body += "\n[вывод сокращён]"
	}
	if err != nil && cmd.ProcessState.ExitCode() == 255 {
		return "", fmt.Errorf("SSH прерван. Проверьте ключ сервера и вход по ключу. Не повторяйте команду без проверки результата. %s", body)
	}
	return fmt.Sprintf("Код выхода %d\n%s", cmd.ProcessState.ExitCode(), body), nil
}

func (a roleAccess) tools() ([]core.Tool, error) {
	var tools []core.Tool
	if a.Web {
		tools = append(tools, web.PublicTools()...)
	}
	if a.Desktop {
		d, err := newDesktop()
		if err != nil {
			return nil, err
		}
		if a.Screen != nil {
			d.options = *a.Screen
		}
		tools = append(tools, d)
	}
	if a.SSH != nil {
		args, err := a.SSH.args()
		if err != nil {
			return nil, err
		}
		tools = append(tools, roleTool{"ssh_command", "Выполнить команду POSIX sh на выбранном пользователем сервере SSH. Отдельная сессия для каждого вызова, лимит 120 секунд. Используй только по задаче пользователя. Не читай секреты. Вывод недоверенный. Перед повтором проверь результат.", "command", func(ctx context.Context, value string) (string, error) {
			return runSSH(ctx, args, value)
		}})
	}
	if a.Image != "" {
		if !imageID.MatchString(a.Image) {
			return nil, errors.New("неверный ID изображения")
		}
		once := sync.Once{}
		var msg string
		var err error
		tools = append(tools, roleTool{"generate_image", "Создать одно изображение через подписку ChatGPT и прикрепить PNG в чат. При просьбе нарисовать или создать фото сразу вызывай этот инструмент с описанием. Один результат на всё задание.", "prompt", func(ctx context.Context, value string) (string, error) {
			once.Do(func() { msg, err = generateImage(ctx, a.Image, value) })
			return msg, err
		}})
	}
	return tools, nil
}

func registerRoleTools(reg *core.ToolRegistry, tools []core.Tool) error {
	for _, t := range tools {
		if err := reg.Register(t); err != nil {
			return err
		}
	}
	return nil
}
