// Package notify sends the system notifications of a run: task finished,
// task failed, a role asks a question, the budget ran out, the data policy
// refused an action. The notifications travel through the platform commands
// (AppleScript on macOS, a PowerShell toast on Windows, notify-send on
// Linux), so they appear even while the interface window has the focus, and
// the sound is played by the platform player, never by the page. The config
// lives in a small JSON file the interface edits through its API.
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Event names the notification kinds the config toggles.
const (
	EventTaskDone  = "task_done"   // a task finished successfully
	EventTaskFail  = "task_failed" // a task failed or was refused
	EventQuestion  = "question"    // a role asks the user a question
	EventBudget    = "budget"      // a slot budget ran out
	EventPolicy    = "policy"      // the data policy refused an action
	EventCancelled = "cancelled"   // a task was cancelled
)

// Events carries the per-event toggles of the config.
type Events struct {
	TaskDone  bool `json:"taskDone"`
	TaskFail  bool `json:"taskFailed"`
	Question  bool `json:"question"`
	Budget    bool `json:"budget"`
	Policy    bool `json:"policy"`
	Cancelled bool `json:"cancelled"`
}

// Config is the notification setup: the master switch, the per-event toggles,
// and the per-event sound flags — every notification can carry its own sound.
type Config struct {
	Enabled bool   `json:"enabled"`
	Events  Events `json:"events"`
	Sounds  Events `json:"sounds"`
}

// UnmarshalJSON reads the config and migrates the old format: a file written
// before the per-event sounds carries a single "sound" boolean, which becomes
// the per-event flags mirroring the event toggles when the new "sounds" block
// is absent.
func (c *Config) UnmarshalJSON(data []byte) error {
	type plain Config
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	*c = Config(p)
	var probe struct {
		Sound  *bool   `json:"sound"`
		Sounds *Events `json:"sounds"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return err
	}
	if probe.Sounds == nil && probe.Sound != nil && *probe.Sound {
		c.Sounds = c.Events
	}
	return nil
}

// Default is the config a fresh run starts with: notifications on, a sound for
// every enabled event, every event except the policy refusals (they are noise
// during a normal run).
func Default() Config {
	events := Events{
		TaskDone: true, TaskFail: true, Question: true,
		Budget: true, Policy: false, Cancelled: false,
	}
	return Config{
		Enabled: true,
		Events:  events,
		Sounds:  events,
	}
}

// Notifier sends the notifications and keeps the config, loaded from the
// file and saved back on every change. It is safe for concurrent use.
type Notifier struct {
	path string
	mu   sync.Mutex
	cfg  Config
	// run executes one platform command; the tests replace it.
	run func(ctx context.Context, name string, args []string) error
}

// New loads the config from the file, falling back to the default when the
// file is missing or broken, and returns the notifier. An empty path keeps
// the notifier deaf: nothing is sent and nothing is saved.
func New(path string) *Notifier {
	n := &Notifier{path: strings.TrimSpace(path), cfg: Default(), run: execCommand}
	if n.path == "" {
		return n
	}
	if cfg, err := Load(n.path); err == nil {
		n.cfg = cfg
	}
	return n
}

// Config returns the current config.
func (n *Notifier) Config() Config {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.cfg
}

// Set applies and saves a new config.
func (n *Notifier) Set(cfg Config) error {
	n.mu.Lock()
	n.cfg = cfg
	path := n.path
	n.mu.Unlock()
	if path == "" {
		return nil
	}
	return cfg.Save(path)
}

// Notify sends one notification when the config enables the event. Both the
// notification and the sound run detached: a slow platform command never
// blocks the caller, and its failure is silently ignored — a notification is
// a courtesy, never a failure of the run. The sound is the one of the event
// and only when its own toggle is on.
func (n *Notifier) Notify(event, title, body string) {
	n.mu.Lock()
	cfg := n.cfg
	n.mu.Unlock()
	if !cfg.Enabled || !cfg.Events.enabledFor(event) {
		return
	}
	n.launch(n.command(title, body))
	if cfg.Sounds.enabledFor(event) {
		n.launch(n.soundCommand(event))
	}
}

// Test sends one notification of the given event right away, whatever the
// toggles say, and always plays the sound of that event, so the user can hear
// every signal from the settings. An empty event sends a generic notice.
func (n *Notifier) Test(event string) {
	title, body := testText(event)
	n.launch(n.command(title, body))
	n.launch(n.soundCommand(event))
}

// testText is the notification a per-event test shows.
func testText(event string) (title, body string) {
	body = "так выглядит это уведомление и так звучит его сигнал"
	switch event {
	case EventTaskDone:
		return "Проверка: задача завершена", body
	case EventTaskFail:
		return "Проверка: задача не выполнена", body
	case EventQuestion:
		return "Проверка: вопрос роли", body
	case EventBudget:
		return "Проверка: исчерпан бюджет", body
	case EventPolicy:
		return "Проверка: отказ политики", body
	case EventCancelled:
		return "Проверка: задача отменена", body
	default:
		return "Agentum — проверка уведомлений", body
	}
}

// enabledFor reports whether the event toggle of this set is on. Both the
// event toggles and the sound flags are Events, so one switch serves both.
func (e Events) enabledFor(event string) bool {
	switch event {
	case EventTaskDone:
		return e.TaskDone
	case EventTaskFail:
		return e.TaskFail
	case EventQuestion:
		return e.Question
	case EventBudget:
		return e.Budget
	case EventPolicy:
		return e.Policy
	case EventCancelled:
		return e.Cancelled
	default:
		return false
	}
}

// launch runs one platform command detached, with a bound so a hung command
// never piles up.
func (n *Notifier) launch(cmd command) {
	if cmd.name == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = n.run(ctx, cmd.name, cmd.args)
	}()
}

// command is one platform invocation: a program and its arguments. An empty
// name means the platform has nothing to run and the call is skipped.
type command struct {
	name string
	args []string
}

// command maps a notification to the platform command; the platform files
// answer for the mapping and the quoting.
func (n *Notifier) command(title, body string) command {
	name, args, ok := notifyArgs(title, body)
	if !ok {
		return command{}
	}
	return command{name: name, args: args}
}

// soundCommand maps the sound of one event to the platform player; an empty
// command means the platform has no reliable player and the notification
// stays silent.
func (n *Notifier) soundCommand(event string) command {
	name, args, ok := soundArgs(event)
	if !ok {
		return command{}
	}
	return command{name: name, args: args}
}

// execCommand runs one platform command to completion.
func execCommand(ctx context.Context, name string, args []string) error {
	return runContext(ctx, name, args...)
}

// Load reads the config file. A missing file is the default config; a broken
// one is an error the caller decides how to treat.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Default(), nil
		}
		return Config{}, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Save writes the config file, creating the directory when missing.
func (c Config) Save(path string) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// runContext runs one command to completion under the context bound.
func runContext(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	return cmd.Run()
}
