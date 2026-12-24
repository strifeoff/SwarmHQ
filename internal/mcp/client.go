package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	mcptransport "github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
)

// Default timeouts of the client. They bound one step each, so a server that
// hangs never holds a question up forever.
const (
	DefaultStartTimeout = 20 * time.Second
	DefaultCallTimeout  = 60 * time.Second
	DefaultShutdownWait = 5 * time.Second

	// DefaultRestartBackoff is the pause before a server that died is started
	// again, so a program that crashes on start-up cannot spin the CPU.
	DefaultRestartBackoff = 250 * time.Millisecond
	// DefaultMaxRestarts bounds how often a server that keeps dying is started
	// again, so a broken program cannot be restarted forever.
	DefaultMaxRestarts = 3
)

// Options are the supervision settings of one server. A field left at zero takes
// the default of the matching constant.
type Options struct {
	// StartTimeout bounds spawning the process and the MCP handshake.
	StartTimeout time.Duration
	// CallTimeout bounds one tools/list or tools/call request.
	CallTimeout time.Duration
	// ShutdownWait bounds how long a server is given to exit on its own before
	// the client removes it.
	ShutdownWait time.Duration
	// RestartBackoff is the pause before a server that died is started again.
	RestartBackoff time.Duration
	// MaxRestarts is how many times a server that died is started again.
	MaxRestarts int
	// Stderr, when set, receives what the server writes to its standard error.
	// Those diagnostics never reach the model.
	Stderr io.Writer
}

func (o Options) withDefaults() Options {
	if o.StartTimeout <= 0 {
		o.StartTimeout = DefaultStartTimeout
	}
	if o.CallTimeout <= 0 {
		o.CallTimeout = DefaultCallTimeout
	}
	if o.ShutdownWait <= 0 {
		o.ShutdownWait = DefaultShutdownWait
	}
	if o.RestartBackoff < 0 {
		o.RestartBackoff = DefaultRestartBackoff
	}
	if o.MaxRestarts <= 0 {
		o.MaxRestarts = DefaultMaxRestarts
	}
	return o
}

// State is what the client knows about its subprocess right now.
type State int

// The states a server can be in.
const (
	// StateStopped is the state before the first start, after a clean shutdown,
	// and while the restart budget is being spent.
	StateStopped State = iota
	// StateRunning means the subprocess is alive and the handshake is done.
	StateRunning
	// StateFailed means the server died and no further start is attempted.
	StateFailed
)

// String renders the state the way the /mcp command shows it.
func (s State) String() string {
	switch s {
	case StateRunning:
		return "запущен"
	case StateFailed:
		return "упал"
	default:
		return "остановлен"
	}
}

// ErrNotRunning reports that a server cannot serve a request right now.
var ErrNotRunning = errors.New("сервер не запущен")

// Client supervises one MCP server process. It starts the subprocess when the
// first request needs it, keeps it alive across requests, starts it again when
// it dies, and stops it for good on Close. A Client is safe for concurrent use.
type Client struct {
	cfg  ServerConfig
	opts Options

	mu sync.Mutex
	// spawnMu serialises the starts, so a restart triggered by the watcher and a
	// start triggered by a request cannot produce two processes at once.
	spawnMu sync.Mutex
	client  *mcpclient.Client
	cmd     *exec.Cmd
	// exited is closed by the watcher once the subprocess is gone, so closing the
	// client can wait for the process without calling Wait a second time.
	exited   chan struct{}
	state    State
	restarts int
	lastErr  error
	closed   bool
	tools    []mcp.Tool
	// onRestart runs after the subprocess is started again, which is when its
	// tool list may differ from the previous one.
	onRestart func()
}

// NewClient returns a client for one server configuration. Nothing is started
// until the first request: a server that is configured but never used never
// costs a process.
func NewClient(cfg ServerConfig, opts Options) *Client {
	return &Client{cfg: cfg, opts: opts.withDefaults()}
}

// Name returns the configured name of the server.
func (c *Client) Name() string { return c.cfg.Name }

// Command returns the command the server is started with, for diagnostics.
func (c *Client) Command() string { return c.cfg.Command }

// OnRestart installs a callback run after the subprocess is started again.
func (c *Client) OnRestart(fn func()) {
	c.mu.Lock()
	c.onRestart = fn
	c.mu.Unlock()
}

// State returns the current state of the subprocess. A server that could not be
// started, or that died, reports a failure even while the restart budget is still
// being spent: "остановлен" means it was never started, not that it is broken.
func (c *Client) State() State {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.client != nil:
		return StateRunning
	case c.lastErr != nil:
		return StateFailed
	default:
		return c.state
	}
}

// LastError returns why the server is in its current state, or nil.
func (c *Client) LastError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastErr
}

// Restarts returns how many times the subprocess has been started again.
func (c *Client) Restarts() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.restarts
}

// CachedTools returns the tools seen on the last successful ListTools.
func (c *Client) CachedTools() []mcp.Tool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]mcp.Tool(nil), c.tools...)
}

// Start makes sure the subprocess is running and the handshake is done. Every
// operation calls it, so a server that is configured but never used stays
// unstarted, and one that died is started again on the next request.
func (c *Client) Start(ctx context.Context) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return fmt.Errorf("сервер %s: закрыт", c.cfg.Name)
	}
	if c.state == StateFailed {
		// The restart budget is spent, so the reason is repeated instead of the
		// process being started again for every request.
		reason := c.lastErr
		c.mu.Unlock()
		if reason == nil {
			reason = ErrNotRunning
		}
		return reason
	}
	if c.client != nil {
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()
	return c.spawn(ctx)
}

// noteFailure records why a start or a run went wrong, and spends one unit of the
// restart budget. A server that cannot even be started is counted the same way as
// one that dies later, so both run out of chances at the same rate.
func (c *Client) noteFailure(err error) {
	c.mu.Lock()
	c.restarts++
	c.lastErr = err
	if c.restarts >= c.opts.MaxRestarts {
		c.state = StateFailed
	}
	c.mu.Unlock()
}

// spawn starts the subprocess and performs the MCP handshake. The caller must
// not hold the mutex. Only one start happens at a time: a restart by the watcher
// and a start by a request arrive together when the server dies during a call,
// and two processes would answer for the same server.
func (c *Client) spawn(ctx context.Context) (err error) {
	c.spawnMu.Lock()
	defer c.spawnMu.Unlock()

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return fmt.Errorf("сервер %s: закрыт", c.cfg.Name)
	}
	if c.client != nil {
		// Another start won the race, so the process is already there.
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()

	deadline, cancel := context.WithTimeout(ctx, c.opts.StartTimeout)
	defer cancel()

	cmd := exec.Command(c.cfg.Command, c.cfg.Args...)
	// The configured variables come after the inherited ones, so they win while
	// the subprocess keeps the PATH and the locale of Agentum.
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if !strings.EqualFold(name, "AGENTUM_TOKEN") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, c.cfg.Environment()...)
	if c.opts.Stderr != nil {
		cmd.Stderr = c.opts.Stderr
	}
	prepare(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("сервер %s: %w", c.cfg.Name, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("сервер %s: %w", c.cfg.Name, err)
	}
	if err := cmd.Start(); err != nil {
		return c.failed(fmt.Errorf("сервер %s: не удалось запустить %q: %w", c.cfg.Name, c.cfg.Command, err))
	}

	// The transport is built on the pipes the client owns, so the client can
	// watch the process itself instead of waiting for the SDK to report death.
	transport := mcptransport.NewIO(stdout, stdin, io.NopCloser(strings.NewReader("")))
	sdk := mcpclient.NewClient(transport)
	if err := sdk.Start(deadline); err != nil {
		discard(cmd)
		return c.failed(fmt.Errorf("сервер %s: не удалось подключиться: %w", c.cfg.Name, err))
	}
	if _, err := sdk.Initialize(deadline, mcp.InitializeRequest{
		Params: mcp.InitializeParams{
			ProtocolVersion: mcp.LATEST_PROTOCOL_VERSION,
			ClientInfo:      mcp.Implementation{Name: "agentum", Version: "1.0"},
		},
	}); err != nil {
		_ = sdk.Close()
		discard(cmd)
		return c.failed(fmt.Errorf("сервер %s: рукопожатие не удалось: %w", c.cfg.Name, err))
	}

	c.mu.Lock()
	c.client = sdk
	c.cmd = cmd
	c.exited = make(chan struct{})
	c.state = StateRunning
	c.lastErr = nil
	notify := c.onRestart
	c.mu.Unlock()
	if notify != nil {
		notify()
	}
	// A server that dies while nobody calls it must still be noticed, so the
	// process is watched on its own goroutine.
	exited := c.exited
	go c.watch(cmd, exited)
	return nil
}

// failed records a start that did not complete and returns the reason unchanged.
func (c *Client) failed(err error) error {
	c.noteFailure(err)
	return err
}

// watch waits for the subprocess to exit and starts it again while the restart
// budget lasts. It runs on its own goroutine and is the only place that waits for
// the process: a second Wait on the same exec.Cmd is a data race.
func (c *Client) watch(cmd *exec.Cmd, exited chan<- struct{}) {
	waitErr := cmd.Wait()
	// Whoever is waiting for the process is told, whether the client was closed
	// or the server crashed.
	if exited != nil {
		close(exited)
	}

	c.mu.Lock()
	// A wait that follows an intentional Close or a replacement is not a crash.
	if c.closed || c.cmd != cmd {
		c.mu.Unlock()
		return
	}
	c.client = nil
	c.cmd = nil
	c.state = StateStopped
	c.lastErr = fmt.Errorf("сервер %s завершился: %w", c.cfg.Name, waitErr)
	c.restarts++
	exhausted := c.restarts >= c.opts.MaxRestarts
	if exhausted {
		c.state = StateFailed
	}
	c.mu.Unlock()

	if exhausted {
		// The budget is spent: the server stays down and says so, instead of
		// being started again for every request.
		return
	}
	if backoff := c.opts.RestartBackoff; backoff > 0 {
		time.Sleep(backoff)
	}
	// spawn records a failed restart itself.
	_ = c.spawn(context.Background())
}

// session is the live SDK client of a running server, taken under the mutex.
func (c *Client) session() (*mcpclient.Client, error) {
	if err := c.Start(context.Background()); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client == nil {
		return nil, fmt.Errorf("%w: сервер %s", ErrNotRunning, c.cfg.Name)
	}
	return c.client, nil
}

// ListTools returns the tools the server offers, starting it when needed.
func (c *Client) ListTools(ctx context.Context) ([]mcp.Tool, error) {
	sdk, err := c.session()
	if err != nil {
		return nil, err
	}
	callCtx, cancel := context.WithTimeout(ctx, c.opts.CallTimeout)
	defer cancel()
	result, err := sdk.ListTools(callCtx, mcp.ListToolsRequest{})
	if err != nil {
		return nil, fmt.Errorf("сервер %s: список инструментов: %w", c.cfg.Name, err)
	}
	tools := append([]mcp.Tool(nil), result.Tools...)
	c.mu.Lock()
	c.tools = tools
	c.mu.Unlock()
	return tools, nil
}

// CallTool invokes one tool and returns what the server answered. The arguments
// are passed to the server as the JSON object they are.
func (c *Client) CallTool(ctx context.Context, name string, args map[string]any) (*mcp.CallToolResult, error) {
	sdk, err := c.session()
	if err != nil {
		return nil, err
	}
	callCtx, cancel := context.WithTimeout(ctx, c.opts.CallTimeout)
	defer cancel()
	result, err := sdk.CallTool(callCtx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{Name: name, Arguments: args},
	})
	if err != nil {
		return nil, fmt.Errorf("сервер %s: вызов %q: %w", c.cfg.Name, name, err)
	}
	return result, nil
}

// Close stops the subprocess and refuses further starts. It is safe to call
// more than once, and it never leaves the process behind.
func (c *Client) Close() error {
	// Taking the spawn lock first means a start that is under way finishes
	// before the client is closed, so its process cannot survive this call.
	c.spawnMu.Lock()
	defer c.spawnMu.Unlock()

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.state = StateStopped
	sdk, cmd, exited := c.client, c.cmd, c.exited
	// Clearing the fields first keeps the watch goroutine from treating this as
	// a crash and restarting the server. A stopped server is not a broken one, so
	// the recorded reason goes away with it.
	c.client, c.cmd, c.exited, c.lastErr = nil, nil, nil, nil
	c.mu.Unlock()

	if sdk == nil {
		return nil
	}
	// Closing the transport shuts the client side of the pipe, which is the
	// signal a well-behaved server uses to exit.
	_ = sdk.Close()
	return reap(cmd, exited, c.opts.ShutdownWait)
}

// reap waits for the process to exit and removes it when it does not. The watcher
// owns the only Wait, so this waits on the channel it closes instead.
func reap(cmd *exec.Cmd, exited chan struct{}, wait time.Duration) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	select {
	case <-exited:
		return nil
	case <-time.After(wait):
	}
	stop(cmd)
	select {
	case <-exited:
		return nil
	case <-time.After(wait):
		return fmt.Errorf("процесс %q не завершился", cmd.Path)
	}
}

// stop asks the process to terminate and then removes it.
func stop(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Signal(os.Interrupt)
	time.Sleep(50 * time.Millisecond)
	_ = cmd.Process.Kill()
}

// discard removes a process whose handshake never completed, so a failed start
// leaves no process and no pipe behind. No watcher exists yet, so this one waits
// for the process itself.
func discard(cmd *exec.Cmd) {
	stop(cmd)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = cmd.Wait()
	}()
	select {
	case <-done:
	case <-time.After(DefaultShutdownWait):
	}
}
