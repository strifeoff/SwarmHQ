package main

// This file checks the contours of the CLI: the state directory each contour
// uses, the lock that refuses a second process of one contour, the guard of
// the self-development specification, and the stamped start line.

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const contourSpec = `{
  "slots": [
    {"role": "orchestrator", "model": "orch", "budgetTokens": 1000}
  ]
}`

// textModelServer answers every chat request with a plain reply.
func textModelServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(textReply("готово")))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestRunContourDirectories checks that the dev contour keeps its journal and
// sessions in .agentum-dev and never sees the state of the stable contour.
func TestRunContourDirectories(t *testing.T) {
	srv := textModelServer(t)
	settings := settingsFile(t, srv.URL)
	spec := projectSpec(t, contourSpec)
	ws := t.TempDir()

	// The dev run writes its state under .agentum-dev.
	var out strings.Builder
	if err := run(settings, strings.NewReader("привет\n/quit\n"), &out, options{workspace: ws, project: spec, contour: "dev"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(ws, ".agentum-dev", "journal.jsonl")); err != nil {
		t.Fatalf("the dev journal was not written: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws, ".agentum", "journal.jsonl")); err == nil {
		t.Error("the dev run touched the stable state directory")
	}

	// The stable run does not pick the dev session up...
	out.Reset()
	if err := run(settings, strings.NewReader("/version\n/quit\n"), &out, options{workspace: ws, project: spec}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "подхвачена сохранённая сессия") {
		t.Errorf("the stable run saw the dev session:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "контур: stable") {
		t.Errorf("/version missed the contour in the project mode:\n%s", out.String())
	}
	// ...and writes its own state under .agentum.
	if _, err := os.Stat(filepath.Join(ws, ".agentum", "journal.jsonl")); err != nil {
		t.Errorf("the stable journal was not written: %v", err)
	}

	// The second dev run picks the dev session up.
	out.Reset()
	if err := run(settings, strings.NewReader("ещё раз\n/quit\n"), &out, options{workspace: ws, project: spec, contour: "dev"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "подхвачена сохранённая сессия") {
		t.Errorf("the dev run did not pick its session up:\n%s", out.String())
	}
}

// TestRunContourBusy checks that a lock file held by a living process refuses
// the run with the clear "contour already running" error, and that a stale
// lock is reused.
func TestRunContourBusy(t *testing.T) {
	srv := textModelServer(t)
	settings := settingsFile(t, srv.URL)
	spec := projectSpec(t, contourSpec)
	ws := t.TempDir()

	dir := filepath.Join(ws, ".agentum")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// The lock of this test process counts as a living holder.
	lock := filepath.Join(dir, "lock")
	if err := os.WriteFile(lock, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	err := run(settings, strings.NewReader("/quit\n"), &out, options{workspace: ws, project: spec})
	if err == nil || !strings.Contains(err.Error(), "контур уже запущен") {
		t.Fatalf("run() = %v, want the busy refusal", err)
	}
	// A lock of a dead process is reused, not refused.
	if err := os.WriteFile(lock, []byte("999999999\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run(settings, strings.NewReader("/quit\n"), &out, options{workspace: ws, project: spec}); err != nil {
		t.Fatalf("a stale lock was not reused: %v", err)
	}
}

const selfDevSpec = `{
  "self_dev": true,
  "slots": [
    {"role": "orchestrator", "model": "orch", "budgetTokens": 1000}
  ]
}`

// TestRunSelfDevGuard walks the guard of the self-development specification:
// -yes is refused, a workspace without .git is refused, -no-git-check bypasses
// the check, and a passing run prints the notice.
func TestRunSelfDevGuard(t *testing.T) {
	srv := textModelServer(t)
	settings := settingsFile(t, srv.URL)
	spec := projectSpec(t, selfDevSpec)
	ws := t.TempDir()

	// -yes is refused with an explanation.
	var out strings.Builder
	err := run(settings, strings.NewReader("/quit\n"), &out, options{workspace: ws, project: spec, autoApprove: true, noGitCheck: true})
	if err == nil || !strings.Contains(err.Error(), "-yes") {
		t.Fatalf("run(-yes) = %v, want the -yes refusal", err)
	}

	// A workspace without .git is refused, with the git init hint.
	err = run(settings, strings.NewReader("/quit\n"), &out, options{workspace: ws, project: spec})
	if err == nil || !strings.Contains(err.Error(), "git init") {
		t.Fatalf("run(no .git) = %v, want the git init hint", err)
	}

	// -no-git-check bypasses the .git check, and the run prints the notice.
	out.Reset()
	if err := run(settings, strings.NewReader("/quit\n"), &out, options{workspace: ws, project: spec, noGitCheck: true}); err != nil {
		t.Fatalf("-no-git-check did not bypass the check: %v", err)
	}
	if !strings.Contains(out.String(), "Контур саморазработки: подтверждения команд обязательны") {
		t.Errorf("the guard notice is missing:\n%s", out.String())
	}

	// A git repository passes the check without the bypass.
	if err := os.MkdirAll(filepath.Join(ws, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run(settings, strings.NewReader("/quit\n"), &out, options{workspace: ws, project: spec}); err != nil {
		t.Fatalf("a git repository was refused: %v", err)
	}
}

// TestBannerLine checks the stamped start line, including the empty stamp of
// a test build.
func TestBannerLine(t *testing.T) {
	if got := bannerLine("dev"); !strings.HasPrefix(got, "Agentum ") || !strings.Contains(got, "контур: dev") {
		t.Errorf("bannerLine(dev) = %q", got)
	}
	savedVersion, savedCommit := version, commit
	version, commit = "", ""
	defer func() { version, commit = savedVersion, savedCommit }()
	if got := bannerLine(""); got != "Agentum dev (none) | контур: stable" {
		t.Errorf("bannerLine(empty stamp) = %q", got)
	}
}
