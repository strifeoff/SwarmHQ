// This file owns the connection: it opens it, keeps it, bounds every operation
// by a timeout, and replaces it when the server drops it.
package sshfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// remote is one live connection to the host: the sessions and files built on
// it, and the canonical project root resolved on it.
type remote struct {
	conn      connAPI
	files     filesAPI
	root      string
	home      string
	server    string
	ids       []identity
	spent     time.Duration
	keepAlive []io.Closer
}

// close ends the connection and everything its setup opened.
func (r *remote) close() error {
	var err error
	note := func(cause error) {
		if cause != nil && err == nil {
			err = cause
		}
	}
	if r.conn != nil {
		note(r.conn.Close())
	}
	for _, closer := range r.keepAlive {
		note(closer.Close())
	}
	return err
}

// resolveRoot returns the canonical project root and the home directory of the
// account. An empty configured root means the home directory; a leading "~" is
// expanded in either case.
func (r *remote) resolveRoot(configured string) (root, home string, err error) {
	home, err = r.files.Getwd()
	if err != nil {
		return "", "", fmt.Errorf("workspace: ssh: cannot read the home directory: %w", err)
	}
	home = path.Clean(home)
	root = home
	if name := expandHome(strings.TrimSpace(configured)); name != "" {
		root, err = r.files.RealPath(name)
		if err != nil {
			return "", "", fmt.Errorf("workspace: ssh: project root %s: %w", configured, err)
		}
	}
	root = path.Clean(root)
	if !path.IsAbs(root) {
		return "", "", fmt.Errorf("workspace: ssh: project root %s is not absolute", root)
	}
	item, err := r.files.Stat(root)
	if err != nil {
		return "", "", fmt.Errorf("workspace: ssh: project root %s: %w", root, err)
	}
	if !item.IsDir() {
		return "", "", fmt.Errorf("workspace: ssh: project root %s is not a directory", root)
	}
	return root, home, nil
}

// connection is what the diagnostics say about the connection last established.
type connection struct {
	server   string
	home     string
	ids      []identity
	password bool
	spend    time.Duration
}

// Workspace is a workspace.Workspace on a remote host: files move through SFTP
// and commands run there through a shell. It is safe for concurrent use, as the
// tools built on it run their calls in parallel.
type Workspace struct {
	cfg      Config
	target   Target
	hostKeys string

	// dial opens a new connection; a field, so a test can replace it.
	dial func(context.Context) (*remote, error)

	mu       sync.Mutex
	live     *remote
	seen     connection
	password atomic.Bool
}

// Open checks the configuration, connects once so that a wrong setting is
// reported right away, and resolves the project root. The connection is kept and
// replaced on its own when the server drops it; Close ends it.
func Open(ctx context.Context, cfg Config) (*Workspace, error) {
	cfg = cfg.withDefaults()
	target, err := cfg.validate()
	if err != nil {
		return nil, err
	}
	keys, err := hostKeyPolicy(cfg, target)
	if err != nil {
		return nil, err
	}
	ws := &Workspace{cfg: cfg, target: target, hostKeys: keys.describe}
	if cfg.Password != nil {
		// A password is only ever asked for on an interactive prompt; the
		// diagnostics report whether it was needed at all.
		ask := cfg.Password
		cfg.Password = func() (string, error) {
			ws.password.Store(true)
			return ask()
		}
	}
	ws.dial = func(ctx context.Context) (*remote, error) {
		return connectRemote(ctx, cfg, target, keys)
	}
	connected, err := ws.dial(ctx)
	if err != nil {
		return nil, err
	}
	ws.live = connected
	ws.remember(connected)
	return ws, nil
}

// remember records what the diagnostics report about a connection. It runs with
// the lock held.
func (ws *Workspace) remember(r *remote) {
	ws.seen = connection{server: r.server, home: r.home, ids: r.ids, password: ws.password.Load(), spend: r.spent}
}

// Root returns the remote project root: the directory every path is confined to
// and the directory commands run in.
func (ws *Workspace) Root() string {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.live != nil {
		return ws.live.root
	}
	return expandHome(strings.TrimSpace(ws.cfg.Root))
}

// Close ends the connection. The workspace stays usable afterwards: the next
// operation opens a new connection.
func (ws *Workspace) Close() error {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.live == nil {
		return nil
	}
	live := ws.live
	ws.live = nil
	return live.close()
}

// connectRemote opens one connection: the TCP connect, the SSH handshake and
// authentication, the SFTP subsystem, and the project root resolved on it.
func connectRemote(ctx context.Context, cfg Config, target Target, keys hostKeys) (*remote, error) {
	started := time.Now()
	methods, ids, closers, err := cfg.auth()
	if err != nil {
		return nil, err
	}
	fail := func(cause error) (*remote, error) {
		for _, closer := range closers {
			_ = closer.Close()
		}
		return nil, cause
	}
	conn, err := (&net.Dialer{Timeout: cfg.ConnectTimeout}).DialContext(ctx, "tcp", target.Address())
	if err != nil {
		return fail(fmt.Errorf("workspace: ssh: %s: %w", target.Address(), err))
	}
	clientConn, chans, reqs, err := ssh.NewClientConn(conn, target.Address(), &ssh.ClientConfig{
		User:            target.User,
		Auth:            methods,
		HostKeyCallback: keys.callback,
		Timeout:         cfg.ConnectTimeout,
	})
	if err != nil {
		_ = conn.Close()
		return fail(fmt.Errorf("workspace: ssh: %s: handshake or authentication: %w", target.Address(), err))
	}
	client := ssh.NewClient(clientConn, chans, reqs)
	files, err := sftp.NewClient(client)
	if err != nil {
		_ = client.Close()
		return fail(fmt.Errorf("workspace: ssh: %s: sftp subsystem: %w", target.Address(), err))
	}
	opened := &remote{conn: sshConn{client}, files: sftpFiles{files}, server: string(client.ServerVersion()), ids: ids, keepAlive: closers}
	root, home, err := opened.resolveRoot(cfg.Root)
	if err != nil {
		_ = opened.close()
		return nil, err
	}
	opened.root, opened.home = root, home
	opened.spent = time.Since(started)
	return opened, nil
}

// current returns the connection to work with, opening a new one when there is
// none, or when force asks for it. Two callers that meet a dropped connection may
// each open one; that race costs one extra connection and nothing else.
func (ws *Workspace) current(force bool) (*remote, error) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if !force && ws.live != nil {
		return ws.live, nil
	}
	if ws.live != nil {
		stale := ws.live
		ws.live = nil
		_ = stale.close()
	}
	opened, err := ws.dial(context.Background())
	if err != nil {
		return nil, err
	}
	ws.live = opened
	ws.remember(opened)
	return opened, nil
}

// call runs one workspace operation on the current connection. It is bounded by
// Config.Timeout, and a connection the server dropped is replaced once, so a
// session that sat idle keeps working instead of failing every call.
func call[T any](ws *Workspace, name string, fn func(*remote) (T, error)) (T, error) {
	first, err := ws.current(false)
	if err != nil {
		var zero T
		return zero, err
	}
	value, err := attempt(ws, name, first, fn)
	if err == nil || !broken(err) {
		return value, err
	}
	second, err := ws.current(true)
	if err != nil {
		var zero T
		return zero, fmt.Errorf("workspace: %s: the connection dropped (%v) and could not be reopened: %w", name, reason(err), err)
	}
	return attempt(ws, name, second, fn)
}

// attempt runs one operation on one connection under the operation timeout. An
// operation that runs out of time is left to finish in the background: the SFTP
// client matches answers by request identifier, so a late reply cannot disturb
// the operation that follows.
func attempt[T any](ws *Workspace, name string, r *remote, fn func(*remote) (T, error)) (T, error) {
	limit := ws.cfg.Timeout
	if limit <= 0 {
		return fn(r)
	}
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := fn(r)
		done <- result{value: value, err: err}
	}()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case got := <-done:
		return got.value, got.err
	case <-timer.C:
		var zero T
		return zero, fmt.Errorf("workspace: %s did not finish in %s", name, limit)
	}
}

// broken reports whether an error means the connection is gone rather than the
// operation failing on the remote host. Only those are worth a reconnect.
func broken(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, net.ErrClosed) {
		return true
	}
	var status *sftp.StatusError
	if errors.As(err, &status) {
		switch status.FxCode() {
		case sftp.ErrSSHFxConnectionLost, sftp.ErrSSHFxNoConnection:
			return true
		}
	}
	return false
}

// reason unwraps an error down to the reason a connection stopped, so the error
// a user reads names the cause and not the wrapper.
func reason(err error) string {
	for {
		unwrapped := errors.Unwrap(err)
		if unwrapped == nil {
			break
		}
		err = unwrapped
	}
	return err.Error()
}
