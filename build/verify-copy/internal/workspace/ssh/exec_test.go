package sshfs

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestRemoteCommand(t *testing.T) {
	got := remoteCommand("/srv/proj", "ls -la")
	want := `cd '/srv/proj' && exec sh -c 'ls -la'`
	if got != want {
		t.Errorf("remoteCommand() = %q, want %q", got, want)
	}
	// A quote inside the command survives, and so does a quote in the root.
	if got := shellQuote("it's"); got != `'it'\''s'` {
		t.Errorf("shellQuote(it's) = %q", got)
	}
	if got := shellQuote(""); got != "''" {
		t.Errorf("shellQuote(empty) = %q, want an empty word", got)
	}
	got = remoteCommand("/srv/o'brien", "echo hi")
	want = `cd '/srv/o'\''brien' && exec sh -c 'echo hi'`
	if got != want {
		t.Errorf("remoteCommand() = %q, want %q", got, want)
	}
}

// newRunWorkspace builds a workspace with the given sessions prepared.
func newRunWorkspace(sessions ...*fakeSession) (*Workspace, *fakeConn) {
	conn := &fakeConn{sessions: sessions}
	ws := &Workspace{cfg: Config{Timeout: time.Second}.withDefaults()}
	ws.dial = func(context.Context) (*remote, error) {
		return &remote{conn: conn, files: newFakeFS(), root: testRoot, home: "/home/user"}, nil
	}
	return ws, conn
}

func TestWorkspaceRunReportsTheOutcome(t *testing.T) {
	session := &fakeSession{output: "hi\n"}
	ws, _ := newRunWorkspace(session)

	var out strings.Builder
	code, err := ws.Run(context.Background(), "echo hi", &out)
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 {
		t.Errorf("Run() code = %d, want 0", code)
	}
	if out.String() != "hi\n" {
		t.Errorf("Run() output = %q, want %q", out.String(), "hi\n")
	}
	if want := remoteCommand(testRoot, "echo hi"); session.command != want {
		t.Errorf("the host was asked to run %q, want %q", session.command, want)
	}
	if !session.closed {
		t.Error("the session was left open")
	}
}

func TestWorkspaceRunTreatsANonZeroCodeAsAResult(t *testing.T) {
	session := &fakeSession{code: 3, output: "нет такого файла\n"}
	ws, _ := newRunWorkspace(session)

	var out strings.Builder
	code, err := ws.Run(context.Background(), "ls net", &out)
	if err != nil {
		t.Fatalf("Run() = %v, want the exit code as a result", err)
	}
	if code != 3 {
		t.Errorf("Run() code = %d, want 3", code)
	}
	if !strings.Contains(out.String(), "нет такого файла") {
		t.Errorf("Run() output = %q, want the output of the command", out.String())
	}
}

func TestWorkspaceRunStopsACommandThatDoesNotFinish(t *testing.T) {
	session := &fakeSession{release: make(chan struct{})}
	ws, _ := newRunWorkspace(session)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := ws.Run(ctx, "sleep 60", io.Discard)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run() = %v, want the deadline to stop the command", err)
	}
	if !session.killed {
		t.Error("the command was not stopped")
	}
	if !session.closed {
		t.Error("the session was left open")
	}
	close(session.release)
}

func TestWorkspaceRunStopsWithACancelledContext(t *testing.T) {
	session := &fakeSession{release: make(chan struct{})}
	ws, _ := newRunWorkspace(session)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(10 * time.Millisecond)
		cancel()
	}()
	_, err := ws.Run(ctx, "sleep 60", io.Discard)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() = %v, want the cancellation to stop the command", err)
	}
	close(session.release)
}

func TestWorkspaceRunRefusesAnEmptyCommand(t *testing.T) {
	ws, _ := newRunWorkspace(&fakeSession{})
	if _, err := ws.Run(context.Background(), "   ", io.Discard); err == nil {
		t.Error("Run accepted an empty command")
	}
}

func TestWorkspaceRunReconnectsAfterADroppedConnection(t *testing.T) {
	first := &fakeSession{err: io.EOF}
	second := &fakeSession{output: "ok"}
	attempts := 0
	ws := &Workspace{cfg: Config{Timeout: time.Second}.withDefaults()}
	ws.dial = func(context.Context) (*remote, error) {
		attempts++
		sessions := []*fakeSession{second}
		if attempts == 1 {
			sessions = []*fakeSession{first}
		}
		return &remote{conn: &fakeConn{sessions: sessions}, files: newFakeFS(), root: testRoot}, nil
	}
	var out strings.Builder
	code, err := ws.Run(context.Background(), "echo ok", &out)
	if err != nil {
		t.Fatalf("Run() after a dropped connection = %v", err)
	}
	if code != 0 || out.String() != "ok" {
		t.Errorf("Run() = %d, %q", code, out.String())
	}
	if attempts != 2 {
		t.Errorf("dial opened %d connections, want 2", attempts)
	}
}
