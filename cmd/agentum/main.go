package main

import (
	"agentum/internal/buildinfo"
	"agentum/internal/caps"
	"agentum/internal/chatgptauth"
	"agentum/internal/core"
	"agentum/internal/mcp"
	"agentum/internal/orchestr"
	"agentum/internal/permissions"
	"agentum/internal/providers"
	"agentum/internal/providers/resolver"
	"agentum/internal/state"
	"agentum/internal/tools/builtin"
	"agentum/internal/workspace"
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

// version and commit are stamped into the binary by scripts/compile.sh with
// -ldflags -X; a build without the stamping keeps the defaults.
var (
	version = buildinfo.DefaultVersion
	commit  = buildinfo.DefaultCommit
)

func main() {
	path := flag.String("config", "settings.json", "путь к настройкам")
	workspaceDir := flag.String("workspace", "", "каталог рабочей области; файловые инструменты агента ограничены этим каталогом")
	yes := flag.Bool("yes", false, "автоматически подтверждать запуск команд инструментом run_command")
	demo := flag.Bool("demo-tools", false, "включить встроенный инструмент echo для проверки агентного цикла")
	project := flag.String("project", "", "путь к спецификации проекта (JSON со списком слотов); включает режим оркестрации")
	fresh := flag.Bool("fresh", false, "в режиме проекта не подхватывать сохранённые сессии слотов из .agentum/sessions")
	contour := flag.String("contour", state.ContourStable, "имя контура: состояние живёт в <корень>/.agentum-<контур> (stable — в .agentum)")
	noGitCheck := flag.Bool("no-git-check", false, "не проверять наличие .git при спецификации self_dev (для тестов)")
	flag.Parse()
	if err := run(*path, os.Stdin, os.Stdout, options{
		demoTools: *demo, workspace: *workspaceDir, autoApprove: *yes, project: *project,
		fresh: *fresh, contour: *contour, noGitCheck: *noGitCheck,
	}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// options holds the command line settings of one run.
type options struct {
	demoTools   bool
	workspace   string
	autoApprove bool
	project     string
	// fresh disables the pickup of the saved slot sessions in the project
	// mode: every slot starts with an empty history.
	fresh bool
	// contour names the state directory the run uses; empty is stable.
	contour string
	// noGitCheck bypasses the .git check of a self_dev specification, for
	// the tests.
	noGitCheck bool
}

// bannerLine is the start line of the run, stamped version and contour.
func bannerLine(contour string) string {
	return buildinfo.Banner(version, commit, contour)
}

func run(path string, input io.Reader, out io.Writer, opts options) error {
	fmt.Fprintln(out, bannerLine(opts.contour))
	data, err := resolver.ReadSettingsFile(path)
	if err != nil {
		return fmt.Errorf("настройки: %w", err)
	}
	settings, err := resolver.ParseSettings(data)
	if err != nil {
		return fmt.Errorf("настройки: %w", err)
	}
	// The ChatGPT subscription tokens live in the stable state directory of
	// the workspace, next to the command permissions; a broken file is a
	// warning, and the ChatGPT provider then asks to sign in again.
	registryOpts := []providers.RegistryOption{}
	if wsDir := strings.TrimSpace(opts.workspace); wsDir != "" {
		if store, storeErr := chatgptauth.Load(state.Dir(wsDir, state.ContourStable)); storeErr != nil {
			fmt.Fprintln(out, "Предупреждение: вход ChatGPT:", storeErr)
		} else if store != nil {
			registryOpts = append(registryOpts, providers.WithChatGPTAuth(store))
		}
	}
	registry, err := providers.NewRegistry(settings, registryOpts...)
	if err != nil {
		return fmt.Errorf("настройки: %w", err)
	}
	// One scanner feeds both the command loop and the run_command confirmations,
	// so prompts never compete for buffered input.
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	confirm := commandApprover(scanner, out, opts.autoApprove)
	// The command permission list lives in the workspace state directory,
	// shared across contours: allowed commands run without the prompt. A
	// broken file is only a warning — every command then asks, as before.
	if wsDir := strings.TrimSpace(opts.workspace); wsDir != "" {
		if list, listErr := permissions.Load(state.Dir(wsDir, state.ContourStable)); listErr != nil {
			fmt.Fprintln(out, "Предупреждение: права команд:", listErr)
		} else {
			confirm = permissions.Wrap(confirm, list)
		}
	}
	tools, wsRoot, err := builtinTools(opts.demoTools, opts.workspace, confirm)
	if err != nil {
		return err
	}
	// The MCP servers named in the settings are started on demand, so a project
	// that does not use them never pays for their processes.
	pool, err := mcpPool(data)
	if err != nil {
		return err
	}
	defer pool.Close()
	if !pool.Empty() {
		if err := pool.Tools(context.Background(), tools); err != nil {
			explainMCPErrors(err, out)
		}
	}
	// The capability packs named in the settings are registered next to the
	// workspace tools; the confirmation callback is the same one run_command
	// uses, so every dangerous operation waits for the user.
	capsCfg, err := caps.DecodeSettings(data)
	if err != nil {
		return err
	}
	if capsCfg != nil {
		vision := caps.ProviderVision(registry.Resolve, settings.Model())
		capsClose, err := caps.Setup(tools, capsCfg, nil, confirm, vision)
		if err != nil {
			capsClose()
			return err
		}
		defer capsClose()
		if names := capsCfg.Names(); len(names) > 0 {
			fmt.Fprintln(out, "Пакеты возможностей:", strings.Join(names, ", "))
		}
	}
	if opts.project != "" {
		return runProject(opts.project, registry, tools, wsRoot, opts, scanner, out, pool)
	}
	fmt.Fprintln(out, "Agentum |", registry.DefaultEndpoint(), "| модель:", settings.Model())
	if len(settings.Providers()) > 1 {
		names := make([]string, 0, len(settings.Providers()))
		for _, cfg := range settings.Providers() {
			names = append(names, cfg.Name)
		}
		fmt.Fprintln(out, "Провайдеры:", strings.Join(names, ", "))
	}
	if wsRoot != "" {
		fmt.Fprintln(out, "Рабочая область:", wsRoot)
	}
	return interact(context.Background(), registry, settings.Model(), scanner, out, tools, pool, bannerLine(opts.contour))
}

// commandApprover answers run_command requests: with -yes every command is
// approved, otherwise the user confirms each one at the prompt.
func commandApprover(scanner *bufio.Scanner, out io.Writer, autoApprove bool) func(string) (bool, error) {
	if autoApprove {
		return func(string) (bool, error) { return true, nil }
	}
	return func(command string) (bool, error) {
		fmt.Fprintf(out, "Запуск команды: %s\nВыполнить? [y/N]: ", command)
		for scanner.Scan() {
			switch strings.ToLower(strings.TrimSpace(scanner.Text())) {
			case "y", "yes", "д", "да":
				return true, nil
			case "", "n", "no", "нет":
				return false, nil
			default:
				fmt.Fprint(out, "Введите y или n: ")
			}
		}
		if err := scanner.Err(); err != nil {
			return false, err
		}
		return false, errors.New("ввод закрыт")
	}
}

// mcpPool builds the MCP servers named in the settings. The settings bytes are
// read once and reused, so the section is parsed from the same file the rest of
// the settings came from.
func mcpPool(data []byte) (*mcp.Pool, error) {
	servers, err := mcp.ParseServers(data)
	if err != nil {
		return nil, fmt.Errorf("настройки: %w", err)
	}
	return mcp.NewPool(servers, mcp.Options{}), nil
}

// builtinTools returns the tools offered to the model and the resolved
// workspace root (empty when no workspace is enabled). The workspace tools
// appear only when a workspace directory is given; -demo-tools adds echo.
func builtinTools(demo bool, workspaceDir string, confirm func(string) (bool, error)) (*core.ToolRegistry, string, error) {
	registry := core.NewToolRegistry()
	if demo {
		if err := registry.Register(builtin.NewEcho()); err != nil {
			return nil, "", err
		}
	}
	if workspaceDir == "" {
		return registry, "", nil
	}
	ws, err := workspace.NewLocalFS(workspaceDir)
	if err != nil {
		return nil, "", fmt.Errorf("рабочая область: %w", err)
	}
	for _, tool := range builtin.NewTools(ws, confirm) {
		if err := registry.Register(tool); err != nil {
			return nil, "", err
		}
	}
	return registry, ws.Root(), nil
}

// printer writes streamed fragments to the terminal: answer text appears as it
// arrives, while tool calls get a line of their own.
type printer struct {
	out  io.Writer
	live bool
}

func (p *printer) event(ev core.StreamEvent) error {
	switch ev.Kind {
	case core.EventText:
		p.live = true
		_, err := io.WriteString(p.out, ev.Text)
		return err
	case core.EventToolCall:
		if ev.Name == "" {
			return nil // Only the first fragment of a call carries its name.
		}
		return p.note(fmt.Sprintf("[инструмент] %s", ev.Name))
	default:
		return nil
	}
}

// note prints a line that is not part of the answer.
func (p *printer) note(text string) error {
	if p.live {
		if err := p.finish(); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintln(p.out, text)
	return err
}

// finish closes the answer line when fragments were written.
func (p *printer) finish() error {
	if !p.live {
		return nil
	}
	p.live = false
	_, err := io.WriteString(p.out, "\n")
	return err
}

func interact(ctx context.Context, rt *providers.Registry, model string, scanner *bufio.Scanner, out io.Writer, tools *core.ToolRegistry, pool *mcp.Pool, banner string) error {
	const help = "/models — список моделей · /use ССЫЛКА — выбрать · /usage — учёт токенов · /new — очистить чат · /mcp — MCP-серверы · /version — версия и контур · /quit — выход"
	fmt.Fprintln(out, help)
	if tools.Len() > 0 {
		fmt.Fprintln(out, "Инструменты:", strings.Join(tools.Names(), ", "))
	}
	stream := &printer{out: out}
	// A failed request is retried on the provider's fallback model; the user
	// learns about the switch from this notice.
	rt.SetFallbackNotifier(func(from, to string) {
		_ = stream.note(fmt.Sprintf("Перехожу на резервную модель: %s (вместо %s)", to, from))
	})
	// The registry itself is the provider: it routes every model reference at
	// request time, so /use only changes the reference.
	var p core.Provider = rt
	// Every conversation starts a new session that keeps the same tools and the
	// same place for streamed text.
	open := func() *core.Session {
		return core.NewSession(p, model).SetTools(tools).SetObserver(stream.event)
	}
	s := open()
	for {
		fmt.Fprint(out, "> ")
		if !scanner.Scan() {
			return scanner.Err()
		}
		text := strings.TrimSpace(scanner.Text())
		if text == "" {
			continue
		}
		cmd, arg, _ := strings.Cut(text, " ")
		arg = strings.TrimSpace(arg)
		switch cmd {
		case "/quit":
			return stream.finish()
		case "/help":
			fmt.Fprintln(out, help)
		case "/new":
			s = open()
			fmt.Fprintln(out, "Чат очищен.")
		case "/mcp":
			mcpCommand(pool, out)
		case "/version":
			fmt.Fprintln(out, banner)
		case "/use":
			if arg == "" {
				fmt.Fprintln(out, "Укажите ID из /models.")
				continue
			}
			if _, _, err := rt.Resolve(arg); err != nil {
				fmt.Fprintln(out, "Не удалось выбрать модель:", err)
				continue
			}
			model = arg
			s = open()
			fmt.Fprintln(out, "Новый чат:", model)
		case "/usage":
			if report := rt.UsageReport(); report != "" {
				fmt.Fprint(out, report)
			} else {
				fmt.Fprintln(out, "Учёт пуст: ещё не было запросов к моделям.")
			}
		case "/models":
			ids, err := rt.Models(ctx)
			if err != nil {
				fmt.Fprintln(out, "Проверьте, запущен ли локальный сервер:", err)
				continue
			}
			for _, id := range ids {
				fmt.Fprintln(out, id)
			}
			if len(ids) == 0 {
				fmt.Fprintln(out, "Нет моделей. Добавьте модель на сервере.")
			}
			// Models configured for the other providers are offered as
			// "provider/model" references even when their server is down.
			for _, alt := range rt.Alternates() {
				fmt.Fprintln(out, alt)
			}
		default:
			if strings.HasPrefix(cmd, "/") {
				fmt.Fprintln(out, help)
				continue
			}
			if model == "" {
				fmt.Fprintln(out, "Сначала введите /models, затем /use ID.")
				continue
			}
			// The answer is printed while it arrives, so only the outcome is
			// reported afterwards.
			_, err := s.Run(ctx, text)
			if finish := stream.finish(); err == nil {
				err = finish
			}
			if err != nil {
				fmt.Fprintln(out, "Ошибка запроса:", translate(err))
				continue
			}
		}
	}
}

// translate turns internal errors into a short Russian message.
func translate(err error) error {
	if errors.Is(err, core.ErrStepLimit) {
		return errors.New("модель слишком долго вызывала инструменты, лимит шагов исчерпан")
	}
	if errors.Is(err, orchestr.ErrBudgetExceeded) {
		return errors.New("исчерпан бюджет токенов слота")
	}
	return err
}
