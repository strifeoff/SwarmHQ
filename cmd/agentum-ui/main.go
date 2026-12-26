// Command agentum-ui runs the Agentum web interface: an HTTP server on the
// loopback interface that serves the embedded front end, drives the project
// through its JSON API, and streams the events of the slots. It prints the
// interface URL with the session token and opens a private app window — the
// system browser with -browser — which -no-open refuses.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"agentum/internal/agentlog"
	"agentum/internal/appwindow"
	"agentum/internal/buildinfo"
	"agentum/internal/caps"
	"agentum/internal/chatgptauth"
	"agentum/internal/devloop"
	"agentum/internal/folderpick"
	"agentum/internal/keystore"
	"agentum/internal/modelstat"
	"agentum/internal/network"
	"agentum/internal/notify"
	"agentum/internal/orchestr"
	"agentum/internal/permissions"
	"agentum/internal/policy"
	"agentum/internal/projects"
	"agentum/internal/providers"
	"agentum/internal/providers/resolver"
	"agentum/internal/qwenauth"
	"agentum/internal/roles"
	"agentum/internal/rollib"
	"agentum/internal/selfdev"
	"agentum/internal/slottools"
	"agentum/internal/state"
	"agentum/internal/uiserver"
)

// version and commit are stamped into the binary by scripts/compile.sh with
// -ldflags -X; a build without the stamping keeps the defaults.
var (
	version = buildinfo.DefaultVersion
	commit  = buildinfo.DefaultCommit
)

func main() {
	if runtime.GOOS == "darwin" {
		if err := prepareMacBundle(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	path := flag.String("config", "settings.json", "путь к настройкам")
	workspaceDir := flag.String("workspace", "", "каталог рабочей области; файловые инструменты агента ограничены этим каталогом")
	yes := flag.Bool("yes", false, "не спрашивать подтверждение запуска команд инструментом run_command")
	demo := flag.Bool("demo-tools", false, "включить встроенный инструмент echo для проверки агентного цикла")
	project := flag.String("project", "", "путь к спецификации проекта (JSON со списком слотов)")
	model := flag.String("model", "", "модель одиночного слота интерфейса (по умолчанию model из настроек)")
	addr := flag.String("addr", "127.0.0.1:0", "локальный адрес интерфейса; порт 0 выбирает свободный")
	noOpen := flag.Bool("no-open", false, "не открывать окно и браузер")
	browserMode := flag.Bool("browser", false, "открывать в системном браузере вместо приватного окна")
	contour := flag.String("contour", state.ContourStable, "имя контура: stable — стабильный контур, иначе dev-контур")
	noGitCheck := flag.Bool("no-git-check", false, "не проверять наличие .git при спецификации self_dev (для тестов)")
	preview := flag.String("preview", "", "открыть готовую веб-сборку с index.html на этом ПК")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *preview != "" {
		if err := previewSite(ctx, *preview, *noOpen); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if err := run(ctx, os.Stdout, options{
		config: *path, workspace: *workspaceDir, autoApprove: *yes, demoTools: *demo,
		project: *project, model: *model, addr: *addr, noOpen: *noOpen, browserMode: *browserMode,
		contour: *contour, noGitCheck: *noGitCheck,
	}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func previewSite(ctx context.Context, dir string, noOpen bool) error {
	project, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer project.Close()
	p, err := devloop.StartPreview(project, ".")
	if err != nil {
		return fmt.Errorf("не удалось открыть сборку с index.html в %s: %w", dir, err)
	}
	defer p.Close()
	fmt.Println("Agentum Preview", p.URL)
	fmt.Println("Для остановки нажмите Ctrl+C или закройте окно.")
	if !noOpen {
		if err := openBrowser(p.URL); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	<-ctx.Done()
	return nil
}

// options holds the command line settings of one run.
type options struct {
	config      string
	workspace   string
	autoApprove bool
	demoTools   bool
	project     string
	model       string
	addr        string
	noOpen      bool
	// browserMode opens the system browser instead of the private app window.
	browserMode bool
	// contour names the run in the interface header and in /api/info;
	// empty is the stable contour.
	contour string
	// noGitCheck bypasses the .git check of a self_dev specification, for
	// the tests.
	noGitCheck bool
}

// bannerLine is the start line of the run, stamped version and contour.
func bannerLine(contour string) string {
	return buildinfo.Banner(version, commit, contour)
}

// run builds the project, starts the interface, and serves it until the context
// is cancelled. The URL with the session token is written to out.
func run(ctx context.Context, out io.Writer, opts options) error {
	if err := checkAddr(opts.addr); err != nil {
		return err
	}
	fmt.Fprintln(out, bannerLine(opts.contour))
	settings, settingsData, err := loadSettings(opts.config)
	if err != nil {
		return err
	}
	// The keystore holds the API keys pasted in the interface, in the stable
	// state directory so both contours share them; a broken file is a warning,
	// not a refusal, so the environment variables still work.
	keysRoot := opts.workspace
	if keysRoot == "" {
		if cwd, cwdErr := os.Getwd(); cwdErr == nil {
			keysRoot = cwd
		}
	}
	keys, keysErr := keystore.Load(state.Dir(keysRoot, state.ContourStable))
	if keysErr != nil {
		fmt.Fprintln(out, "Предупреждение: хранилище ключей:", keysErr)
		keys = nil
	}
	// The command permission list lives next to the keystore, shared by both
	// contours: an allowance given once carries to every run. A broken file
	// is a warning — every command then simply asks, as before.
	perms, permsErr := permissions.Load(state.Dir(keysRoot, state.ContourStable))
	if permsErr != nil {
		fmt.Fprintln(out, "Предупреждение: права команд:", permsErr)
		perms = nil
	}
	// Notifications are shared across the contours: the config file lives in
	// the stable state directory, next to the keystore, so both contours speak
	// with the same settings.
	notifier := notify.New(filepath.Join(state.Dir(keysRoot, state.ContourStable), "notify.json"))
	// The ChatGPT subscription tokens live in the same stable state directory
	// as the keystore, so one browser sign-in serves both contours. A broken
	// file is a warning, not a refusal: the ChatGPT provider then simply asks
	// to sign in again.
	chatgptStore, chatgptErr := chatgptauth.Load(state.Dir(keysRoot, state.ContourStable))
	if chatgptErr != nil {
		fmt.Fprintln(out, "Предупреждение: вход ChatGPT:", chatgptErr)
		chatgptStore = nil
	}
	// The Qwen sign-in lives in the same stable state directory too: one
	// browser sign-in serves both contours, and a broken file is again a
	// warning, not a refusal.
	qwenStore, qwenErr := qwenauth.Load(state.Dir(keysRoot, state.ContourStable))
	if qwenErr != nil {
		fmt.Fprintln(out, "Предупреждение: вход Qwen:", qwenErr)
		qwenStore = nil
	}
	registryOpts := []providers.RegistryOption{}
	if keys != nil {
		registryOpts = append(registryOpts, providers.WithKeySource(keys.Get))
	}
	if chatgptStore != nil {
		registryOpts = append(registryOpts, providers.WithChatGPTAuth(chatgptStore))
	}
	if qwenStore != nil {
		registryOpts = append(registryOpts, providers.WithQwenAuth(qwenStore))
	}
	baseRegistry, err := providers.NewRegistry(settings, registryOpts...)
	if err != nil {
		return fmt.Errorf("настройки: %w", err)
	}
	var readKey func(string) string
	if keys != nil {
		readKey = keys.Get
	}
	registry := network.New(state.Dir(keysRoot, state.ContourStable), settings, baseRegistry, readKey)
	defer registry.Close()
	// The model health checker probes the configured providers in the
	// background, so the role cards can show whether each model server is
	// online, steady, or offline without any request waiting for the network.
	models := modelstat.New(registry, 0, 0)
	models.Start()
	defer models.Stop()
	// In the chat mode the project folders live in a file next to the settings;
	// the active one is the workspace the roles' file tools work in, and the
	// plain chat is the empty one. The first start seeds the file from the
	// -workspace flag, so the folder the run began in becomes the first project.
	// The project mode keeps the workspace of the specification and the flag.
	projectsPath := ""
	wsForTools := opts.workspace
	if strings.TrimSpace(opts.project) == "" {
		projectsPath = filepath.Join(filepath.Dir(opts.config), projects.FileName)
		initial := opts.workspace
		if initial != "" {
			if abs, absErr := filepath.Abs(initial); absErr == nil {
				initial = abs
			}
		}
		doc, selectedPath, err := projects.LoadForHost(projectsPath, initial)
		if err != nil {
			return fmt.Errorf("проекты: %w", err)
		}
		if selectedPath != projectsPath {
			fmt.Fprintln(out, "Для этой системы используется локальный список проектов:", selectedPath)
			projectsPath = selectedPath
		}
		wsForTools = doc.Current
	}
	journal := agentlog.NewJournal(0)
	// Without -yes every command waits for an answer in the browser; with -yes
	// nothing is asked at all. The asker carries the questions a role puts to
	// the user; it works in both modes, since a question needs an answer.
	var confirmer uiserver.Confirmer = autoApprove{}
	if !opts.autoApprove {
		confirmer = uiserver.NewBroker(journal)
	}
	// The auto-approval switch sits in front of the confirmer: while it is
	// on, commands are approved without a dialog; the interface toggles it
	// through /api/approve. Its state persists to the state directory, so a
	// user who turns it on keeps it on across restarts — the bolt in the
	// composer reflects and controls the saved state.
	approveGate := uiserver.NewApproveGateFile(confirmer, filepath.Join(state.Dir(keysRoot, state.ContourStable), "autoapprove"))
	asker := uiserver.NewAsker(journal)
	// The approval wrapper skips the dialog for commands the permission list
	// allows; everything else still waits for the user.
	approve := permissions.Wrap(approveGate.Ask, perms)
	pool, wsRoot, err := toolPool(opts.demoTools, wsForTools, approve, asker, journal)
	if err != nil {
		return err
	}
	// The guard of the self-development contour: -yes is refused, and the
	// workspace must be a git repository so every change has a state to
	// return to.
	if opts.project != "" {
		if err := guardProject(opts, wsRoot, out); err != nil {
			return err
		}
	}
	// The whole capability pool is always registered next to the workspace
	// tools, so the role editor can grant any capability to any role and it
	// works: the user's own caps section is honoured where the settings name
	// one, a zero default otherwise. The heavy work of every pack is lazy, so
	// registering them costs nothing until a role actually uses one. The
	// confirmation callback is the auto-approval switch in front of the
	// broker of the interface: while the switch is on, every dangerous
	// operation of every pack runs without a dialog, and the dialog returns
	// the moment the switch goes off.
	capsCfg, err := caps.DecodeSettings(settingsData)
	if err != nil {
		return err
	}
	full := caps.Full(capsCfg)
	vision := caps.ProviderVision(registry.Resolve, settings.Model())
	capsClose, err := caps.Setup(pool, full, journal, approveGate.Ask, vision)
	if err != nil {
		capsClose()
		return err
	}
	defer capsClose()
	if names := full.Names(); len(names) > 0 {
		fmt.Fprintln(out, "Пакеты возможностей:", strings.Join(names, ", "))
	}
	// In the chat mode the roles live in a file next to the settings; the
	// project mode keeps the roles of its specification.
	rolesPath := ""
	if strings.TrimSpace(opts.project) == "" {
		rolesPath = filepath.Join(filepath.Dir(opts.config), roles.FileName)
		// The role library captures the roles that exist at the start, so a role
		// removed from the chat later is still remembered in the catalog. Seeding
		// is best-effort: a failure here never stops the run, and the picker
		// seeds the library again on the first open if it is still missing.
		if err := rollib.Seed(filepath.Join(filepath.Dir(rolesPath), rollib.FileName), rolesPath); err != nil {
			fmt.Fprintln(out, "Предупреждение: библиотека ролей:", err)
		}
	}
	slots, err := projectSlots(opts.project, rolesPath, settings, opts.model, pool)
	if err != nil {
		return err
	}
	// A slot that names an ssh workspace gets its own connection; the password
	// would have to be typed into a terminal the interface has none of, so the
	// interface uses a key or the ssh agent only.
	tools := slottools.New(slottools.Options{
		Pool:    pool,
		Approve: approve,
		Journal: journal,
	})
	defer tools.Close()
	// The state directory of the contour holds the saved session histories, so
	// a restart continues the conversations instead of beginning them anew.
	// The directory is created on demand when the first session is saved.
	sessionRoot := wsRoot
	if sessionRoot == "" {
		if cwd, cwdErr := os.Getwd(); cwdErr == nil {
			sessionRoot = cwd
		}
	}
	// The dialog list is the user's conversation history, and it belongs to the
	// program, not to a folder: it lives beside the settings file, in the state
	// directory of this contour, so the chats stay visible no matter which
	// project folder is open — selecting a folder moves the workspace, not the
	// settings. The directory is created on the first save.
	dialogsPath := ""
	if anchor := dialogsAnchor(opts.config, sessionRoot); anchor != "" {
		dialogsPath = filepath.Join(state.Dir(anchor, opts.contour), "dialogs.json")
	}
	// The display preference is the user's own: like the notifications it
	// lives in the stable state directory, shared by the contours, so the
	// look survives a contour switch and a restart.
	appearancePath := filepath.Join(state.Dir(keysRoot, state.ContourStable), "appearance.json")
	// The record of a running interface: a start — the double-click one in
	// particular — reads it to learn that an interface is already up instead of
	// launching a second one. The record goes away with the run; one left by a
	// killed process is simply overwritten by the next start.
	pidDir := wsRoot
	if pidDir == "" {
		if cwd, cwdErr := os.Getwd(); cwdErr == nil {
			pidDir = cwd
		}
	}
	// The native window close ends the process through terminate:, which skips
	// the deferred cleanup above: the hook runs its fast part — the packs'
	// processes, the slot connections, and the record of this run — before the
	// exit, so a browser a tool started does not outlive the window and a stale
	// record cannot make the next start believe an interface is still up.
	appwindow.SetTerminateHook(func() {
		capsClose()
		_ = tools.Close()
		if pidDir != "" {
			_ = state.RemovePID(pidDir, opts.contour)
		}
	})
	// The project is built through a variable the session hook of OnTaskDone
	// refers to, so the callback can save the finished slot's history without
	// the compile-time cycle of a closure over its own declaration.
	var project *orchestr.Project
	var effective *policy.Effective
	if opts.project != "" {
		data, readErr := os.ReadFile(opts.project)
		if readErr != nil {
			return readErr
		}
		spec, parseErr := orchestr.ParseSpec(data)
		if parseErr != nil {
			return parseErr
		}
		infos := append(registry.ProviderInfos(), policy.ProviderInfo{Name: "Network"})
		effective, err = spec.DataPolicy.Resolve(infos)
		if err != nil {
			return err
		}
	}
	project, err = orchestr.NewProject(orchestr.Options{
		Network: registry, Policy: effective,
		Slots: slots, Provider: registry, Pool: pool, Journal: journal,
		NewSlotTools: tools.Tools(),
		// The session of the finished slot is persisted here, on its own
		// goroutine, so the file always holds the last completed turn.
		OnTaskDone: func(task *orchestr.Task) {
			saveSession(project, sessionRoot, opts.contour, task.Role)
		},
	})
	if err != nil {
		return fmt.Errorf("проект: %w", err)
	}
	defer project.Shutdown()
	// The saved histories are picked up before the first request, under the
	// same model-and-workspace check the CLI applies.
	restoreSessions(project, sessionRoot, opts.contour, out)

	// The session token may come from the environment: a contour restart
	// passes the token of the running process through it, so the open page
	// keeps working after the program replaces itself. The bound address is
	// kept for the same reason: the restart re-binds the same port, so the
	// page reconnects without a new link.
	token := strings.TrimSpace(os.Getenv("AGENTUM_TOKEN"))
	boundAddr := ""
	// cleanup ends the app window and removes the private profile. The restart
	// hook runs it before the process replaces itself, and the shutdown runs it
	// when the context is done; it starts as a no-op for browser mode and for
	// the window-opening step that has not run yet.
	cleanup := func() {}
	var server *uiserver.Server
	var coordinator *uiserver.LocalFoundation
	if wsRoot != "" {
		coordinator = uiserver.NewLocalFoundation(wsRoot, opts.contour, registry, effective)
		if err := coordinator.EnableAutomation(wsRoot, registry, project, notifier); err != nil {
			fmt.Fprintln(out, "Не удалось открыть локальный координатор:", err)
		}
		defer coordinator.Close()
	}
	server, err = uiserver.New(uiserver.Options{
		Foundation: coordinator,
		Network:    registry, Project: project, Journal: journal, Usage: registry.Tracker(), Confirm: confirmer,
		ApproveGate: approveGate,
		Endpoint:    registry.DefaultEndpoint(), Workspace: wsRoot, Run: runName(opts),
		Version: version, Commit: commit, Contour: opts.contour,
		SettingsPath: opts.config,
		RolesPath:    rolesPath,
		ProjectsPath: projectsPath,
		DialogsPath:  dialogsPath,
		PickFolder:   folderpick.PickFolder,
		ToolPool:     pool,
		SlotsBuilder: func(doc *roles.Doc) ([]orchestr.SlotSpec, error) {
			return buildSlots(doc, settings, opts.model, pool)
		},
		KeyStore:       keys,
		ChatGPTAuth:    chatgptStore,
		QwenAuth:       qwenStore,
		AppearancePath: appearancePath,
		Perms:          perms,
		Models:         models,
		Notify:         notifier,
		Ask:            asker,
		Token:          token,
		Restart: func(contour string) {
			// The window belongs to the process that opened it: it goes with
			// the process, and the new run opens a fresh one.
			cleanup()
			args := os.Args[1:]
			if boundAddr != "" {
				args = withAddr(args, boundAddr)
			}
			restartContour(server.Token(), contour, args)
		},
	})
	if err != nil {
		return fmt.Errorf("интерфейс: %w", err)
	}
	listener, err := listenRetry(opts.addr)
	if err != nil {
		return fmt.Errorf("адрес: %w", err)
	}
	defer listener.Close()
	boundAddr = listener.Addr().String()

	// The record of this run: written once the address is bound, so a start
	// that reads it finds an interface that is really serving. It goes away
	// with the run — through the deferred cleanup, and through the terminate
	// hook when the window ends the process before the defers get their turn.
	if pidDir != "" {
		if err := state.WritePID(pidDir, opts.contour, os.Getpid()); err != nil {
			fmt.Fprintln(out, "Предупреждение: не записан идентификатор запуска:", err)
		} else {
			defer state.RemovePID(pidDir, opts.contour)
		}
	}

	url := interfaceURL(listener.Addr(), server.Token())
	fmt.Fprintln(out, "Agentum UI |", registry.DefaultEndpoint(), "| слотов:", len(slots))
	fmt.Fprintln(out, url)
	if wsRoot != "" {
		fmt.Fprintln(out, "Рабочая область:", wsRoot)
	}
	// The native Apple window owns the main thread for the life of the run:
	// serving and the shutdown move to goroutines, and the run ends when the
	// window closes or the context is done. When no native window is possible,
	// the run falls through to the app window or the browser.
	if !opts.noOpen && !opts.browserMode && appwindow.NativeSupported() {
		return runNative(ctx, out, url, server, listener)
	}
	fmt.Fprintln(out, "Останов: Ctrl+C")
	if !opts.noOpen {
		// The cleanup ends the window and removes the private profile; a run
		// killed without cleanup leaves the profile for the sweep of the next
		// start. Once guards the shutdown and the restart hook, which may run
		// close to each other.
		open := openInterface(out, url, opts.browserMode)
		var once sync.Once
		cleanup = func() { once.Do(open) }
	}
	defer cleanup()

	// A long answer streams for as long as it takes, so only the wait for the
	// request head is bounded here.
	httpServer := &http.Server{Handler: server.Handler(), ReadHeaderTimeout: 10 * time.Second}
	served := make(chan error, 1)
	go func() { served <- httpServer.Serve(listener) }()
	select {
	case err := <-served:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		// The window goes first: its streams end with it, and the shutdown
		// does not wait for a page that is no longer there.
		cleanup()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdown); err != nil {
			// A stream that outlived the window still holds the shutdown;
			// closing the connections is the honest end of the run.
			_ = httpServer.Close()
		}
		return nil
	}
}

// runNative serves the interface while the native Apple window is open. The
// window owns the main thread, so serving and the shutdown live in goroutines:
// the run ends when the window closes or the context is done, and the server
// goes down with it either way.
func runNative(ctx context.Context, out io.Writer, url string, server *uiserver.Server, listener net.Listener) error {
	httpServer := &http.Server{Handler: server.Handler(), ReadHeaderTimeout: 10 * time.Second}
	served := make(chan error, 1)
	go func() { served <- httpServer.Serve(listener) }()
	go func() {
		select {
		case err := <-served:
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				fmt.Fprintln(out, "сервер:", err)
			}
		case <-ctx.Done():
		}
		// The run is over either way: the server goes down and the window
		// ends, the request delivered to the thread that runs its loop.
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdown); err != nil {
			_ = httpServer.Close()
		}
		appwindow.TerminateNative()
	}()
	fmt.Fprintln(out, "Окно: WebKit (движок Apple); диалоги и сессии сохраняются в каталоге состояния")
	fmt.Fprintln(out, "Останов: закрыть окно или Ctrl+C")
	if err := appwindow.OpenNative(url); err != nil {
		return fmt.Errorf("нативное окно: %w", err)
	}
	// The window closed, so the page — with its event streams — is gone: the
	// server is closed at once instead of waiting out the shutdown bound for
	// pages that will never answer.
	_ = httpServer.Close()
	return nil
}

// runName names the run in the interface header.
func runName(opts options) string {
	if opts.project != "" {
		return "проект " + opts.project
	}
	return "диалог ролей"
}

// dialogsAnchor picks the directory the dialog list of the contour lives in:
// the directory of the settings file when the run knows one, so the chats stay
// with the program and survive switching the project folder — the workspace
// moves with the folder, the settings do not. The state root of the workspace
// is the fallback for a run without a settings file.
func dialogsAnchor(config, fallback string) string {
	config = strings.TrimSpace(config)
	if config == "" {
		return fallback
	}
	dir := filepath.Dir(config)
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return dir
}

// guardProject enforces the guard rules of a self-development specification
// given with -project: the -yes flag is refused, and the workspace must be a
// git repository unless -no-git-check bypasses the check. A passing guard
// prints the notice of the mode.
func guardProject(opts options, wsRoot string, out io.Writer) error {
	data, err := os.ReadFile(opts.project)
	if err != nil {
		return fmt.Errorf("проект: %w", err)
	}
	spec, err := orchestr.ParseSpec(data)
	if err != nil {
		return fmt.Errorf("проект: %w", err)
	}
	if !spec.SelfDev {
		return nil
	}
	root := wsRoot
	if root == "" {
		if cwd, err := os.Getwd(); err == nil {
			root = cwd
		}
	}
	if err := selfdev.Check(true, opts.autoApprove, opts.noGitCheck, root); err != nil {
		return fmt.Errorf("проект: %w", err)
	}
	fmt.Fprintln(out, selfdev.Notice)
	return nil
}

// loadSettings reads and parses the settings file.
func loadSettings(path string) (*resolver.Settings, []byte, error) {
	data, err := resolver.ReadSettingsFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("настройки: %w", err)
	}
	settings, err := resolver.ParseSettings(data)
	if err != nil {
		return nil, nil, fmt.Errorf("настройки: %w", err)
	}
	return settings, data, nil
}

// checkAddr requires a loopback address: the interface must never be reachable
// from another machine.
func checkAddr(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("некорректный адрес %q", addr)
	}
	if host == "" || !uiserver.IsLoopback(host) {
		return fmt.Errorf("интерфейс слушает только локальный адрес, получен %q", host)
	}
	return nil
}

// interfaceURL builds the address to open, carrying the session token in the
// fragment: a fragment is never sent to a server, so the token stays with the
// page that opens the link.
func interfaceURL(addr net.Addr, token string) string {
	host, port, err := net.SplitHostPort(addr.String())
	if err != nil {
		host, port = "127.0.0.1", "0"
	}
	switch host {
	case "", "0.0.0.0", "::", "*":
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/#token=" + token
}

// autoApprove confirms every command without asking; it is what -yes means.
type autoApprove struct{}

func (autoApprove) Ask(string) (bool, error) { return true, nil }

func (autoApprove) Resolve(string, bool) bool { return false }
