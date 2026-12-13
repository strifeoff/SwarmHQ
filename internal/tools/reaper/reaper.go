// Package reaper provides the REAPER capability pack of Agentum: it generates
// ReaScript (Python) projects for REAPER, runs them through the configured
// script bridge, and sends OSC commands over UDP. The path to the REAPER
// binary and the bridge live in the pack configuration; a missing REAPER
// answers with a clear message the model understands, and the agent keeps
// running. Every script run waits for the user's confirmation, and the result
// of a render is a file the tool names as an artifact, never base64 in the
// context.
package reaper

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"agentum/internal/agentlog"
	"agentum/internal/core"
	sshfs "agentum/internal/workspace/ssh"
)

// DefaultTimeout bounds one REAPER operation; MaxTimeout is the largest the
// tool arguments may ask for.
const (
	DefaultTimeout = 120 * time.Second
	MaxTimeout     = 30 * time.Minute
	// DefaultOSCPPort is the default destination port of the EEL OSC plugin.
	DefaultOSCPPort = 9165
	// bridgeName is the ReaScript bridge file the pack writes next to the
	// generated project.
	bridgeName = "agentum_bridge.py"
)

// Approve confirms a dangerous action before it runs, with the shape of the
// run_command confirmation. A nil Approve disables every tool of the pack.
type Approve func(description string) (bool, error)

// Config describes where REAPER lives and how the pack reaches it.
type Config struct {
	// ReaBin names the REAPER binary the local bridge starts. Empty means the
	// pack does not run scripts locally.
	ReaBin string
	// Python names the Python interpreter that runs the ReaScript bridge.
	// Empty uses "python3".
	Python string
	// Bridge is the path of the ReaScript bridge file; empty uses the copy the
	// pack writes next to the generated project.
	Bridge string
	// Host is the "host:port" of a remote REAPER workspace; when it is set,
	// every script runs there over SSH and ReaBin names the remote binary.
	Host string
	// SSH carries the connection defaults of the remote workspace.
	SSH sshfs.Config
	// OSCAddr is the "host:port" the OSC commands go to; empty uses
	// 127.0.0.1:9165.
	OSCAddr string
	// Timeout bounds one operation when the tool arguments do not name one.
	Timeout time.Duration
}

// Options configures the journal and the confirmation.
type Options struct {
	// Journal records the events of every operation; nil records nothing.
	Journal *agentlog.Journal
	// Slot names the journal slot the events are recorded under; empty uses
	// "reaper".
	Slot string
	// Approve confirms the script runs; nil disables the pack.
	Approve Approve
}

// Runner runs one command and collects its output, the same shape the OS pack
// uses. The real implementation starts a process or an SSH command; tests
// inject a fake.
type Runner interface {
	Run(ctx context.Context, name string, args []string, timeout time.Duration) (string, error)
}

// osSender sends one UDP datagram; tests inject a fake here.
type osSender interface {
	Send(addr string, data []byte) error
}

// Pack owns one REAPER configuration and the tools that act on it.
type Pack struct {
	cfg  Config
	opts Options

	mu     sync.Mutex
	runner Runner
	sender osSender
	// remote is the SSH workspace of Config.Host, opened on first use.
	remote *sshfs.Workspace
}

// New returns the pack with its tools. Nothing is started until a tool runs.
func New(cfg Config, opts Options) *Pack {
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.OSCAddr == "" {
		cfg.OSCAddr = "127.0.0.1:" + strconv.Itoa(DefaultOSCPPort)
	}
	if cfg.Python == "" {
		cfg.Python = "python3"
	}
	if opts.Slot == "" {
		opts.Slot = "reaper"
	}
	return &Pack{cfg: cfg, opts: opts, sender: netSend{}}
}

// Tools returns the REAPER tools in registration order.
func (p *Pack) Tools() []core.Tool {
	return []core.Tool{
		&writeMIDI{p},
		&addGroove{p},
		&renderProject{p},
		&oscPlay{p},
		&oscRaw{p},
	}
}

// Close ends the remote connection the pack opened, if any.
func (p *Pack) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.remote == nil {
		return nil
	}
	ws := p.remote
	p.remote = nil
	return ws.Close()
}

// confirm asks the user whether the script may run.
func (p *Pack) confirm(description string) (bool, error) {
	if p.opts.Approve == nil {
		return false, errNoConfirmer{}
	}
	return p.opts.Approve(description)
}

// errNoConfirmer reports that the confirmation is unavailable, so the
// operation is refused instead of running.
type errNoConfirmer struct{}

func (errNoConfirmer) Error() string {
	return "подтверждение пользователя недоступно: операция отклонена"
}

// op records one operation on the event journal.
func (p *Pack) op(tool, detail, state string) {
	if p.opts.Journal == nil {
		return
	}
	p.opts.Journal.Record(p.opts.Slot, agentlog.KindCapabilityOp, map[string]string{
		"pack": "reaper", "tool": tool, "detail": clip(detail, 300), "state": state,
	})
}

// missing records an operation that could not run because REAPER or the
// script bridge is absent.
func (p *Pack) missing(tool, what string) {
	if p.opts.Journal == nil {
		return
	}
	p.opts.Journal.Record(p.opts.Slot, agentlog.KindCapabilityMissing, map[string]string{
		"pack": "reaper", "tool": tool, "missing": clip(what, 300),
	})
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

// timeoutFor bounds one operation: the argument wins when positive, the config
// default otherwise, and MaxTimeout is the ceiling.
func (p *Pack) timeoutFor(seconds int) time.Duration {
	if seconds > 0 {
		t := time.Duration(seconds) * time.Second
		if t > MaxTimeout {
			return MaxTimeout
		}
		return t
	}
	return p.cfg.Timeout
}

// sendOSC sends one OSC datagram to the configured address. The tool that
// calls it decides whether the operation needs a confirmation.
func (p *Pack) sendOSC(address string, args ...float64) error {
	err := p.sender.Send(p.cfg.OSCAddr, oscMessage(address, args...))
	if err != nil {
		p.op("osc", address, "error")
		return fmt.Errorf("OSC %s на %s: %w", address, p.cfg.OSCAddr, err)
	}
	p.op("osc", address, "done")
	return nil
}
