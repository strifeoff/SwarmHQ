package foundation

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type generator func(context.Context, string, string, string) (string, error)

func (generator) Models() []string { return []string{"local/one"} }
func (f generator) Generate(ctx context.Context, m, i, d string) (string, error) {
	return f(ctx, m, i, d)
}
func testOpen(t *testing.T, base, root string, g Generator) *Engine {
	t.Helper()
	e, err := Open(base, root, "dev", g)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	return e
}
func fixture(t *testing.T) (string, string, Command) {
	t.Helper()
	base, root := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("Private line\r\nAgentum uses Go.\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return base, root, Command{Action: Start, Key: "new-run-1", Input: Input{Source: "README.md", Quote: "Agentum uses Go.", Manual: &Proposal{"components", "Written in Go", "Go"}}}
}
func mustDo(t *testing.T, e *Engine, c Command) Run {
	t.Helper()
	r, err := e.Do(c)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func waitRun(t *testing.T, e *Engine, id string, state State) Run {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for {
		r, err := e.Run(id)
		if err != nil {
			t.Fatal(err)
		}
		if r.State == state {
			return r
		}
		if time.Now().After(end) {
			t.Fatalf("expected %s, got %s (%s)", state, r.State, r.Failure)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
func decision(r Run) Command {
	return Command{Key: "decision-01", Action: Approve, RunID: r.ID, Revision: r.Revision, Digest: r.Digest}
}

func TestResumeAndIdempotentApproval(t *testing.T) {
	base, root, c := fixture(t)
	e := testOpen(t, base, root, nil)
	if other, err := Open(base, root, "dev", nil); !errors.Is(err, ErrBusy) {
		if other != nil {
			other.Close()
		}
		t.Fatalf("second writer: %v", err)
	}
	r := mustDo(t, e, c)
	pending := waitRun(t, e, r.ID, Waiting)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = testOpen(t, base, root, nil)
	if replay := mustDo(t, e, c); replay.ID != r.ID || replay.Revision != 1 {
		t.Fatal("not a replay")
	}
	if v, err := e.Overview(); err != nil || len(v.Runs) != 1 || v.Runs[0].Digest != pending.Digest {
		t.Fatal("lost draft", err)
	}
	cmd := decision(pending)
	stale := cmd
	stale.Digest = "wrong"
	if _, err := e.Do(stale); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	stale = cmd
	stale.Revision--
	if _, err := e.Do(stale); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			v, err := e.Do(cmd)
			if err != nil || v.BoardRevision != 1 || v.State != Completed {
				t.Error("approval", err)
			}
		})
	}
	wg.Wait()
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = testOpen(t, base, root, nil)
	if mustDo(t, e, cmd).BoardRevision != 1 {
		t.Fatal("approval duplicated")
	}
	cmd.Action = Reject
	if _, err := e.Do(cmd); !errors.Is(err, ErrConflict) {
		t.Fatal("reused key", err)
	}
	board, err := e.Board(0)
	if err != nil || len(board) != 1 || board[0].Evidence != "Go" || board[0].Snapshot != r.Snapshot {
		t.Fatal(board, err)
	}
	events, err := e.Events(1)
	if err != nil || len(events) != 2 || events[0].Type != "approval.required" || events[1].Type != "knowledge.applied" || events[1].Sequence != 3 {
		t.Fatal(events, err)
	}
	other := testOpen(t, base, t.TempDir(), nil)
	if _, err := other.Run(r.ID); !errors.Is(err, ErrMissing) {
		t.Fatal("project leak")
	}
	if board, err := other.Board(0); err != nil || len(board) != 0 {
		t.Fatal("wrong project", err)
	}
}
func TestRollbackAndSourceDrift(t *testing.T) {
	base, root, c := fixture(t)
	e := testOpen(t, base, root, nil)
	pending := waitRun(t, e, mustDo(t, e, c).ID, Waiting)
	cmd := decision(pending)
	db := e.repo.(*local).db
	if _, err := db.Exec("CREATE TRIGGER stop_event BEFORE INSERT ON events BEGIN SELECT RAISE(FAIL,'out of disk'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Do(cmd); err == nil {
		t.Fatal("expected write error")
	}
	if b, err := e.Board(0); err != nil || len(b) != 0 {
		t.Fatal("partial commit", err)
	}
	if r, err := e.Run(pending.ID); err != nil || r.State != Waiting {
		t.Fatal("partial approval", err)
	}
	if _, err := db.Exec("DROP TRIGGER stop_event"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("Agentum uses Go. Other text."), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Do(cmd); !errors.Is(err, ErrSource) {
		t.Fatal("changed snapshot accepted", err)
	}
	cmd.Action = Reject
	if mustDo(t, e, cmd).State != Rejected {
		t.Fatal("reject")
	}
}
func TestInvalidOutputAndRetryLimit(t *testing.T) {
	base, root, c := fixture(t)
	c.Input.Manual = nil
	c.Input.Model = "local/one"
	var calls atomic.Int32
	e := testOpen(t, base, root, generator(func(ctx context.Context, m, i, d string) (string, error) {
		if strings.Contains(d, "Private") || !strings.Contains(d, c.Input.Quote) || m != "local/one" || i != Instructions {
			t.Error("excessive or wrong context")
		}
		return []string{
			`{"section":"tests","fact":"ok","evidence":"Go","next_stage":"completed"}`,
			`{"section":"tests","fact":"ok","evidence":"missing"}`,
			`{"section":"tests","fact":"ok","fact":"bad","evidence":"Go"}`,
		}[calls.Add(1)-1], nil
	}))
	for n := 1; n <= 3; n++ {
		r := waitRun(t, e, mustDo(t, e, c).ID, Failed)
		if r.Failure != "invalid_output" || r.Attempt != n {
			t.Fatal(r)
		}
		c = Command{Key: "retry-id-" + strings.Repeat("x", n), Action: Retry, RunID: r.ID, Revision: r.Revision}
	}
	if _, err := e.Do(c); !errors.Is(err, ErrConflict) {
		t.Fatal("unbounded retry", err)
	}
}
func TestDeniedAndCancelled(t *testing.T) {
	base, root, c := fixture(t)
	c.Input.Manual = nil
	c.Input.Model = "Network/other"
	called := make(chan struct{})
	e := testOpen(t, base, root, generator(func(ctx context.Context, m, i, d string) (string, error) {
		close(called)
		<-ctx.Done()
		return `{"section":"tests","fact":"late","evidence":"Go"}`, nil
	}))
	if _, err := e.Do(c); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	c.Input.Model = "local/one"
	c.Input.Source = "../README.md"
	if _, err := e.Do(c); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	c.Input.Source = "README.md"
	r := mustDo(t, e, c)
	select {
	case <-called:
	case <-time.After(3 * time.Second):
		t.Fatal("generator not started")
	}
	mustDo(t, e, Command{Key: "cancel-01", Action: Cancel, RunID: r.ID, Revision: r.Revision})
	e.wg.Wait()
	waitRun(t, e, r.ID, Cancelled)
	events, err := e.Events(0)
	if err != nil || len(events) != 4 || events[0].Type != "permission.denied" {
		t.Fatal(events, err)
	}
}

func TestCrashRecovery(t *testing.T) {
	if base := os.Getenv("AGENTUM_TEST_CRASH_DB"); base != "" {
		e, err := Open(base, base, "dev", generator(func(context.Context, string, string, string) (string, error) { select {} }))
		if err != nil {
			t.Fatal(err)
		}
		mustDo(t, e, Command{Key: "crash-01", Action: Start, Input: Input{Source: "VERSION", Quote: "v1", Model: "local/one"}})
		os.Exit(37) // Deliberately skip Close with a dispatched attempt.
	}
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "VERSION"), []byte("v1"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashRecovery$")
	cmd.Env = append(os.Environ(), "AGENTUM_TEST_CRASH_DB="+base)
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 37 {
		t.Fatalf("child: %v %s", err, out)
	}
	e := testOpen(t, base, base, nil)
	v, err := e.Overview()
	if err != nil || len(v.Runs) != 1 || v.Runs[0].State != Failed || v.Runs[0].Failure != "interrupted" {
		t.Fatal(v, err)
	}
}
func TestRejectFutureSchema(t *testing.T) {
	base, root, _ := fixture(t)
	e := testOpen(t, base, root, nil)
	path := filepath.Join(base, e.ProjectID(), "foundation.db")
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("PRAGMA user_version=999"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if e, err := Open(base, root, "dev", nil); err == nil {
		e.Close()
		t.Fatal("opened newer schema")
	}
}
