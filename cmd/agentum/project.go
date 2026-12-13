package main

// This file implements the project mode of the CLI: several slots run side by
// side, the orchestrator slot delegates work to the other slots through the
// task tools, and every step is recorded in the event journal behind /events.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"

	"agentum/internal/agentlog"
	"agentum/internal/core"
	"agentum/internal/mcp"
	"agentum/internal/orchestr"
	"agentum/internal/providers"
	"agentum/internal/selfdev"
	"agentum/internal/slottools"
	"agentum/internal/state"
)

// runProject starts the project mode: it reads the project specification,
// builds the slots on the shared provider registry, and runs the command loop
// until /quit.
func runProject(specPath string, registry *providers.Registry, pool *core.ToolRegistry, wsRoot string, opts options, scanner *bufio.Scanner, out io.Writer, servers *mcp.Pool) error {
	data, err := os.ReadFile(specPath)
	if err != nil {
		return fmt.Errorf("проект: %w", err)
	}
	spec, err := orchestr.ParseSpec(data)
	if err != nil {
		return fmt.Errorf("проект: %w", err)
	}
	// The guard of the self-development contour: -yes is refused, and the
	// workspace must be a git repository so every change has a state to
	// return to.
	root := wsRoot
	if root == "" {
		if cwd, err := os.Getwd(); err == nil {
			root = cwd
		}
	}
	if spec.SelfDev {
		if err := selfdev.Check(true, opts.autoApprove, opts.noGitCheck, root); err != nil {
			return fmt.Errorf("проект: %w", err)
		}
		fmt.Fprintln(out, selfdev.Notice)
	}
	// The data policy of the project is resolved against the configured
	// providers before anything starts; an absent section means the strictest
	// policy: only local providers, and no internet tools.
	projectPolicy, err := spec.DataPolicy.Resolve(registry.ProviderInfos())
	if err != nil {
		return fmt.Errorf("проект: %w", err)
	}
	ui := &projectUI{out: out}
	// Every slot gets the tools of the workspace it names: the run workspace for
	// the local slots, its own connection for the ssh ones. The password is only
	// ever asked for here, at the prompt.
	slots := slottools.New(slottools.Options{
		Pool:     pool,
		Approve:  commandApprover(scanner, out, false),
		Password: sshPassword(scanner, out),
	})
	defer slots.Close()
	// The journal is appended to the state directory of the contour, and the
	// saved journal of previous runs of this contour is read back before the
	// project starts. A state directory another living process holds refuses
	// the run: two writers would interleave the journal and the sessions.
	journal := agentlog.NewJournal(0)
	rs, err := openRunState(wsRoot, opts.contour, journal, out)
	if err != nil {
		return err
	}
	defer rs.Close()
	var project *orchestr.Project
	project, err = orchestr.NewProject(orchestr.Options{
		Slots:        spec.Slots,
		Provider:     registry,
		Pool:         pool,
		Policy:       projectPolicy,
		NewSlotTools: slots.Tools(),
		Journal:      journal,
		OnTaskDone: func(task *orchestr.Task) {
			// The orchestrator's answer is streamed live and its errors are
			// reported by the command loop; only worker tasks get a notice.
			if task.Role != orchestr.OrchestratorRole {
				ui.noteTask(task)
			}
			// The session of the finished slot is persisted here, on its own
			// goroutine, so the file always holds the last completed turn.
			saveSession(project, rs, task.Role)
		},
	})
	if err != nil {
		return fmt.Errorf("проект: %w", err)
	}
	defer project.Shutdown()
	restoreSessions(project, rs, opts.fresh, out)
	fmt.Fprintln(out, "Проект |", registry.DefaultEndpoint(), "| слотов:", len(spec.Slots))
	if wsRoot != "" {
		fmt.Fprintln(out, "Рабочая область:", wsRoot)
	}
	for _, role := range project.Roles() {
		slot, ok := project.Slot(role)
		if !ok {
			continue
		}
		if ws := slot.Workspace(); !ws.UsesRunWorkspace() {
			fmt.Fprintf(out, "Слот «%s»: рабочая область %s\n", role, ws.String())
		}
	}
	if orch := project.Orchestrator(); orch != nil {
		orch.SetStreamer(streamTo(ui))
	}
	return projectLoop(project, slots, ui, scanner, servers, bannerLine(opts.contour))
}

// runState ties the run to its persistence directory inside the workspace:
// the journal file it appends to, and the session files it reads and writes.
// A state directory that cannot be opened disables persistence — the run
// keeps working with an in-memory journal — and says so; a directory held by
// a living process refuses the run instead. An empty root (no -workspace)
// falls back to the current directory, the same place the "." workspace root
// of a slot specification resolves to.
type runState struct {
	root    string
	contour string
	writer  *state.JournalWriter
}

// openRunState prepares the persistence of one run: it claims the state
// directory of the contour inside the workspace, opens the journal file,
// reads the saved journal back into the in-memory one, and installs the sink
// that appends every new event to the file.
func openRunState(wsRoot, contour string, journal *agentlog.Journal, out io.Writer) (*runState, error) {
	root := wsRoot
	if root == "" {
		cwd, err := os.Getwd()
		if err != nil {
			fmt.Fprintln(out, "Состояние: каталог недоступ, журнал и сессии не сохраняются:", err)
			return &runState{}, nil
		}
		root = cwd
	}
	dir := state.Dir(root, contour)
	writer, err := state.OpenJournalWriter(dir, 0)
	if err != nil {
		if errors.Is(err, state.ErrBusy) {
			return nil, err
		}
		fmt.Fprintln(out, "Состояние: журнал не открывается, только в памяти:", err)
		return &runState{root: root, contour: contour}, nil
	}
	events, err := state.ReadJournal(state.JournalPath(root, contour), agentlog.DefaultMaxEvents)
	if err != nil {
		fmt.Fprintln(out, "Состояние: сохранённый журнал не дочитан:", err)
	} else if len(events) > 0 {
		journal.Load(events)
		fmt.Fprintf(out, "Состояние: журнал дочитан — %d записей.\n", len(events))
	}
	journal.SetSink(func(ev agentlog.Event) { _ = writer.Append(ev) })
	return &runState{root: root, contour: contour, writer: writer}, nil
}

// Close releases the journal file; it is safe on a run without persistence.
func (rs *runState) Close() {
	if rs.writer != nil {
		_ = rs.writer.Close()
	}
}

// restoreSessions picks up the saved history of every slot of the contour
// whose model and workspace still match the saved one. The -fresh flag skips
// it entirely.
func restoreSessions(project *orchestr.Project, rs *runState, fresh bool, out io.Writer) {
	if fresh || rs.root == "" {
		return
	}
	for _, role := range project.Roles() {
		slot, ok := project.Slot(role)
		if !ok {
			continue
		}
		sess, err := state.LoadSession(rs.root, rs.contour, role)
		if err != nil {
			continue // missing or unreadable: the slot starts fresh
		}
		if sess.Model != slot.Model() || sess.Workspace != slot.Workspace().String() {
			continue // the session was held under other settings
		}
		slot.RestoreHistory(sess.History)
		fmt.Fprintf(out, "Слот «%s»: подхвачена сохранённая сессия (%d сообщ.).\n", role, len(sess.History))
	}
}

// saveSession writes the history of one slot into its file of the run state.
// It runs on the slot goroutine right after the slot's task settled, which is
// the only moment its session is quiescent.
func saveSession(project *orchestr.Project, rs *runState, role string) {
	if rs == nil || rs.root == "" || project == nil {
		return
	}
	slot, ok := project.Slot(role)
	if !ok {
		return
	}
	_ = state.SaveSession(rs.root, rs.contour, role, slot.Model(), slot.Workspace().String(), slot.History())
}

// sshPassword asks for the SSH password at the prompt. It is the only way a
// password reaches the workspace: never a flag, never a settings file. An empty
// answer means "try the key only", which lets the connection fail with the
// host's own message.
func sshPassword(scanner *bufio.Scanner, out io.Writer) func() (string, error) {
	return func() (string, error) {
		fmt.Fprint(out, "Пароль SSH (пусто — только ключ): ")
		if !scanner.Scan() {
			if err := scanner.Err(); err != nil {
				return "", err
			}
			return "", errors.New("ввод закрыт")
		}
		return strings.TrimSpace(scanner.Text()), nil
	}
}

// streamTo prints the answer of a slot as it arrives: text appears live, and
// tool calls get a line of their own.
func streamTo(ui *projectUI) func(*orchestr.Task, core.StreamEvent) error {
	return func(_ *orchestr.Task, ev core.StreamEvent) error {
		switch ev.Kind {
		case core.EventText:
			return ui.text(ev.Text)
		case core.EventToolCall:
			if ev.Name != "" {
				ui.line("[инструмент] %s", ev.Name)
			}
		}
		return nil
	}
}

// lineWriter turns the project UI into an io.Writer, so a helper written against
// a plain writer prints through the UI lock instead of interleaving with an
// answer that is still streaming.
type lineWriter struct{ ui *projectUI }

func (w lineWriter) Write(p []byte) (int, error) {
	// The UI adds the newline itself, so the trailing one of the helper is
	// dropped instead of leaving an empty line behind.
	text := strings.TrimRight(string(p), "\n")
	if text == "" {
		return len(p), nil
	}
	for _, line := range strings.Split(text, "\n") {
		w.ui.line("%s", line)
	}
	return len(p), nil
}

// projectUI serialises every write of the project mode, so streamed answers,
// task notices, and the command prompt never interleave mid-line.
type projectUI struct {
	mu   sync.Mutex
	out  io.Writer
	live bool
}

// text prints a streamed fragment of an answer.
func (u *projectUI) text(fragment string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.live = true
	_, err := io.WriteString(u.out, fragment)
	return err
}

// line prints a whole line, closing an answer line left open by streaming.
func (u *projectUI) line(format string, args ...any) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.finishLine()
	fmt.Fprintf(u.out, format+"\n", args...)
}

// prompt prints the command prompt.
func (u *projectUI) prompt() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.finishLine()
	fmt.Fprint(u.out, "> ")
}

func (u *projectUI) finishLine() {
	if u.live {
		u.live = false
		_, _ = io.WriteString(u.out, "\n")
	}
}

// noteTask reports the outcome of a finished background task.
func (u *projectUI) noteTask(task *orchestr.Task) {
	switch task.State() {
	case orchestr.StateDone:
		u.line("Задача %s (%s): готова", task.ID, task.Role)
	case orchestr.StateCancelled:
		u.line("Задача %s (%s): отменена", task.ID, task.Role)
	case orchestr.StateFailed:
		u.line("Задача %s (%s): ошибка: %v", task.ID, task.Role, task.Err())
	}
}

// projectLoop is the command loop of the project mode. Plain text is a
// question to the orchestrator slot; its answer is streamed while it arrives.
func projectLoop(project *orchestr.Project, slots *slottools.Builder, ui *projectUI, scanner *bufio.Scanner, servers *mcp.Pool, banner string) error {
	const help = "/slots — слоты · /policy — политика данных · /use ССЫЛКА — модель оркестратора · /connect [РОЛЬ] — проверка рабочей области · /spawn РОЛЬ ЗАПРОС — задача в фоне · /cancel [ID|all] — отмена · /events [N] — журнал · /mcp — MCP-серверы · /version — версия и контур · /quit — выход"
	ui.line(help)
	ui.line("Текст без команды — вопрос оркестратору.")
	for {
		ui.prompt()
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
			return nil
		case "/help":
			ui.line(help)
		case "/slots":
			printSlots(project, ui)
		case "/policy":
			policyCommand(project, ui)
		case "/use":
			useCommand(project, ui, arg)
		case "/connect":
			connectCommand(project, slots, ui, arg)
		case "/spawn":
			spawnCommand(project, ui, arg)
		case "/cancel":
			cancelCommand(project, ui, arg)
		case "/events":
			eventsCommand(project, ui, arg)
		case "/mcp":
			// The list is printed through the project UI, so it never lands in
			// the middle of an answer that is still streaming.
			mcpCommand(servers, lineWriter{ui})
		case "/version":
			ui.line("%s", banner)
		default:
			if strings.HasPrefix(cmd, "/") {
				ui.line(help)
				continue
			}
			askOrchestrator(project, ui, text)
		}
	}
}

// askOrchestrator sends the question to the orchestrator slot and waits for
// the answer, which is streamed while it arrives.
func askOrchestrator(project *orchestr.Project, ui *projectUI, text string) {
	orch := project.Orchestrator()
	if orch == nil {
		ui.line("В проекте нет слота-оркестратора.")
		return
	}
	task, err := project.Spawn(orch.Role(), text, "cli")
	if err != nil {
		ui.line("Не удалось создать задачу: %v", err)
		return
	}
	<-task.Done()
	if task.Err() != nil {
		ui.line("Ошибка запроса: %v", translate(task.Err()))
	}
}

// spawnCommand starts a background task in the named slot.
func spawnCommand(project *orchestr.Project, ui *projectUI, arg string) {
	role, prompt, ok := strings.Cut(arg, " ")
	role = strings.TrimSpace(role)
	prompt = strings.TrimSpace(prompt)
	if !ok || role == "" || prompt == "" {
		ui.line("Использование: /spawn РОЛЬ ЗАПРОС")
		return
	}
	task, err := project.Spawn(role, prompt, "cli")
	if err != nil {
		ui.line("Не удалось создать задачу: %v", err)
		return
	}
	ui.line("Задача %s создана в слоте %s (в фоне).", task.ID, task.Role)
}

// cancelCommand cancels one task, or every task when the argument is empty
// or "all".
func cancelCommand(project *orchestr.Project, ui *projectUI, arg string) {
	if arg == "" || strings.EqualFold(arg, "all") {
		project.CancelAll()
		ui.line("Отмена отправлена всем задачам.")
		return
	}
	if err := project.Cancel(arg); err != nil {
		ui.line("Не удалось отменить: %v", err)
		return
	}
	ui.line("Задача %s: отмена отправлена.", arg)
}

// eventsCommand prints the newest journal events.
func eventsCommand(project *orchestr.Project, ui *projectUI, arg string) {
	limit := 15
	if arg != "" {
		n, err := strconv.Atoi(arg)
		if err != nil || n <= 0 {
			ui.line("Использование: /events [число]")
			return
		}
		limit = n
	}
	events := project.Journal().Snapshot()
	if len(events) > limit {
		events = events[len(events)-limit:]
	}
	if len(events) == 0 {
		ui.line("Журнал пуст.")
		return
	}
	ui.line("%s", strings.TrimRight(agentlog.Format(events), "\n"))
}

// connectCommand checks the workspace of one slot and prints what the
// connection looks like: for an ssh workspace it also runs one command on the
// host and one file round trip inside the remote root.
func connectCommand(project *orchestr.Project, slots *slottools.Builder, ui *projectUI, role string) {
	ctx, cancel := context.WithTimeout(context.Background(), slottools.ConnectTimeout)
	defer cancel()
	name, report, err := slottools.Connect(ctx, project, role, slots.Options())
	if err != nil {
		ui.line("Не удалось проверить рабочую область %s: %v", name, err)
		return
	}
	ui.line("Рабочая область: %s", name)
	for _, item := range []struct{ label, value string }{
		{"Цель", report.Target},
		{"Сервер", report.Server},
		{"Домашний каталог", report.Home},
		{"Корень проекта", report.Root},
		{"Ключи", strings.Join(report.Identities, ", ")},
		{"Ключи хостов", report.HostKeys},
		{"Пароль", yesNo(report.Password)},
		{"Команда", report.Commands},
		{"Песочница", report.Sandbox},
		{"Время", report.Elapsed.String()},
	} {
		if item.value == "" {
			continue
		}
		ui.line("  %s: %s", item.label, item.value)
	}
}

// yesNo renders a boolean the way the interface prints a setting.
func yesNo(value bool) string {
	if value {
		return "использовался"
	}
	return "не требовался"
}

// printSlots renders one line per slot: model, provider under the data
// policy, budget, spend, tools, state.
func printSlots(project *orchestr.Project, ui *projectUI) {
	for _, role := range project.Roles() {
		slot, _ := project.Slot(role)
		state := "свободен"
		if id := slot.RunningTask(); id != "" {
			state = "занят задачей " + id
		}
		tools := "нет"
		if names := slot.Tools(); len(names) > 0 {
			tools = strings.Join(names, ", ")
		}
		ui.line("Слот «%s»: модель %s · %s · бюджет %d · израсходовано %d · инструменты: %s · %s",
			slot.Role(), slot.Model(), providerLine(slot), slot.Budget(), slot.Spent(), tools, state)
	}
}

// providerLine describes the provider of a slot and its state under the data
// policy of the project, the way /slots reports it.
func providerLine(slot *orchestr.Slot) string {
	info, allowed := slot.PolicyInfo()
	if info.Name == "" {
		return "провайдер: неизвестен"
	}
	kind := "локальный"
	if !info.Local {
		kind = "облачный"
	}
	state := "разрешён политикой"
	if !allowed {
		state = "запрещён политикой"
	}
	return fmt.Sprintf("провайдер %s (%s, %s)", info.Name, kind, state)
}

// policyCommand prints the data policy of the project and the state of every
// slot under it.
func policyCommand(project *orchestr.Project, ui *projectUI) {
	if pol := project.Policy(); pol != nil {
		ui.line("Политика данных проекта: %s", pol.Describe())
	} else {
		ui.line("Политика данных проекта: не задана.")
	}
	for _, role := range project.Roles() {
		slot, _ := project.Slot(role)
		ui.line("Слот «%s»: %s", role, providerLine(slot))
	}
}

// useCommand switches the model of the orchestrator slot. The data policy is
// checked again: a provider the project forbids is refused with a
// policy_denied event, and the slot keeps its model.
func useCommand(project *orchestr.Project, ui *projectUI, ref string) {
	orch := project.Orchestrator()
	if orch == nil {
		ui.line("В проекте нет слота-оркестратора.")
		return
	}
	if ref == "" {
		ui.line("Использование: /use ССЫЛКА")
		return
	}
	if err := orch.SetModel(ref); err != nil {
		ui.line("Не удалось выбрать модель: %v", translate(err))
		return
	}
	ui.line("Оркестратор переключён на %s.", ref)
}
