// This file runs commands on the remote host, which is what makes run_command
// work the same in a local and in a remote workspace.
package sshfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Run runs command on the remote host in the project root, through sh, and
// copies the combined output to out. A non-zero exit code is a result, not an
// error. The command is stopped when ctx is done.
func (ws *Workspace) Run(ctx context.Context, command string, out io.Writer) (int, error) {
	if strings.TrimSpace(command) == "" {
		return -1, errors.New("workspace: ssh: no command given")
	}
	live, err := ws.current(false)
	if err != nil {
		return -1, err
	}
	code, err := ws.execute(ctx, live, command, out)
	if err == nil || !broken(err) {
		return code, err
	}
	// The connection dropped, so the command never reached the host: run it once
	// more on a new connection.
	reopened, err := ws.current(true)
	if err != nil {
		return -1, fmt.Errorf("workspace: ssh: the connection dropped (%v) and could not be reopened: %w", reason(err), err)
	}
	return ws.execute(ctx, reopened, command, out)
}

// execute runs one command on one connection and waits for its outcome, stopping
// the command when the caller is done waiting.
func (ws *Workspace) execute(ctx context.Context, r *remote, command string, out io.Writer) (int, error) {
	session, err := r.conn.newSession()
	if err != nil {
		return -1, err
	}
	defer session.Close()
	if err := session.Start(out, remoteCommand(r.root, command)); err != nil {
		return -1, err
	}
	type outcome struct {
		code int
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		code, err := session.Wait()
		done <- outcome{code: code, err: err}
	}()
	select {
	case got := <-done:
		return got.code, got.err
	case <-ctx.Done():
		// Killing the session also ends the wait, so the goroutine above does not
		// outlive this call for long.
		_ = session.Kill()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return -1, context.DeadlineExceeded
		}
		return -1, ctx.Err()
	}
}

// remoteCommand builds the command line the host runs: it changes to the project
// root and runs the command through sh, quoting both safely.
func remoteCommand(root, command string) string {
	return "cd " + shellQuote(root) + " && exec sh -c " + shellQuote(command)
}

// shellQuote writes a string as one POSIX shell word: single quotes, with every
// inner quote closed and reopened.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
