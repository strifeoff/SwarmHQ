// Package ospack provides the OS automation tools of Agentum: opening a URL
// with the system handler, running the platform scripting language (AppleScript
// on macOS, PowerShell on Windows, a shell script on Linux), and raising
// system notifications. Programmatic control is preferred over pixel
// automation: every operation is a plain command with a timeout, every
// dangerous one waits for the user's confirmation, and a platform that does
// not support an operation answers with a clear tool error instead of a crash.
// Every operation is recorded on the event journal.
package ospack

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"

	"agentum/internal/agentlog"
	"agentum/internal/core"
)

// DefaultTimeout bounds one operation; MaxTimeout is the largest timeout the
// tool arguments may ask for.
const (
	DefaultTimeout = 60 * time.Second
	MaxTimeout     = 10 * time.Minute
)

// Approve confirms a dangerous action before it runs. It has the shape of the
// run_command confirmation: the CLI asks at the prompt, the web interface shows
// a dialog. A nil Approve disables every operation of the pack.
type Approve func(description string) (bool, error)

// Execer runs one command and collects its output. The real implementation
// starts a process; tests inject a fake.
type Execer interface {
	Run(ctx context.Context, name string, args []string, timeout time.Duration) (string, error)
}

// Options configures the pack.
type Options struct {
	// Journal records the events of every operation; nil records nothing.
	Journal *agentlog.Journal
	// Slot names the journal slot the events are recorded under; empty uses "os".
	Slot string
	// Timeout bounds one operation when the tool arguments do not name one;
	// non-positive uses DefaultTimeout.
	Timeout time.Duration
	// Exec runs the commands; nil uses the real process runner.
	Exec Execer
	// LookPath finds the program an operation needs; nil uses the real search.
	LookPath func(string) (string, error)
}

// NewTools returns the OS automation tools in registration order. A nil
// approve disables every operation: the tools then report that confirmation is
// unavailable instead of running anything.
func NewTools(opts Options, approve Approve) []core.Tool {
	if opts.Slot == "" {
		opts.Slot = "os"
	}
	if opts.Timeout <= 0 {
		opts.Timeout = DefaultTimeout
	}
	if opts.Exec == nil {
		opts.Exec = osExecer{}
	}
	if opts.LookPath == nil {
		opts.LookPath = exec.LookPath
	}
	p := pack{opts: opts, approve: approve}
	return []core.Tool{
		&openURL{pack: p},
		&runScript{pack: p, kind: "applescript", toolName: "run_applescript"},
		&runScript{pack: p, kind: "powershell", toolName: "run_powershell"},
		&runScript{pack: p, kind: "shell", toolName: "run_shell_script"},
		&notify{pack: p},
	}
}

// pack carries the shared settings of the tools of one registry.
type pack struct {
	opts    Options
	approve Approve
}

// confirm asks the user whether the operation may run.
func (p pack) confirm(description string) (bool, error) {
	if p.approve == nil {
		return false, errors.New("подтверждение пользователя недоступно: операция отклонена")
	}
	return p.approve(description)
}

// op records one operation on the event journal.
func (p pack) op(tool, detail, state string) {
	if p.opts.Journal == nil {
		return
	}
	p.opts.Journal.Record(p.opts.Slot, agentlog.KindCapabilityOp, map[string]string{
		"pack": "os", "tool": tool, "detail": clip(detail, 300), "state": state,
	})
}

// missing records an operation that could not run because the platform or a
// system tool is absent.
func (p pack) missing(tool, what string) {
	if p.opts.Journal == nil {
		return
	}
	p.opts.Journal.Record(p.opts.Slot, agentlog.KindCapabilityMissing, map[string]string{
		"pack": "os", "tool": tool, "missing": clip(what, 300),
	})
}

// timeoutFor bounds one operation: the argument wins when positive, the pack
// default otherwise, and MaxTimeout is the ceiling.
func (p pack) timeoutFor(seconds int) time.Duration {
	if seconds > 0 {
		t := time.Duration(seconds) * time.Second
		if t > MaxTimeout {
			return MaxTimeout
		}
		return t
	}
	return p.opts.Timeout
}

// clip trims text to n runes for the journal and the confirmations.
func clip(text string, n int) string {
	text = strings.TrimSpace(text)
	runes := []rune(text)
	if len(runes) <= n {
		return text
	}
	return string(runes[:n]) + "…"
}
