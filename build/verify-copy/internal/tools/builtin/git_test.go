package builtin

import (
	"context"
	"io"
	"os/exec"
	"strings"
	"testing"

	"agentum/internal/workspace"
)

// gitRepo prepares a workspace with a git repository in it, skipping the test
// when git is not installed.
func gitRepo(t *testing.T) *workspace.LocalFS {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git не установлен")
	}
	ws := newWS(t)
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = ws.Root()
	if err := cmd.Run(); err != nil {
		t.Skipf("git init не удался: %v", err)
	}
	return ws
}

// remoteWS is a workspace that runs its commands elsewhere: the git tool must
// refuse it.
type remoteWS struct{ *workspace.LocalFS }

func (remoteWS) Run(context.Context, string, io.Writer) (int, error) { return 0, nil }

// TestSplitArgs checks the quote-aware splitting of a git command line.
func TestSplitArgs(t *testing.T) {
	cases := []struct {
		command string
		want    []string
	}{
		{"status", []string{"status"}},
		{"log --oneline -5", []string{"log", "--oneline", "-5"}},
		{"commit -m 'сообщение с пробелами'", []string{"commit", "-m", "сообщение с пробелами"}},
		{`commit -m "текст"`, []string{"commit", "-m", "текст"}},
		{"  diff   HEAD  ", []string{"diff", "HEAD"}},
		{"", nil},
	}
	for _, c := range cases {
		got, err := splitArgs(c.command)
		if err != nil {
			t.Errorf("splitArgs(%q) error: %v", c.command, err)
			continue
		}
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("splitArgs(%q) = %v, want %v", c.command, got, c.want)
		}
	}
	if _, err := splitArgs("commit -m 'незакрытая"); err == nil {
		t.Error("splitArgs accepted an unclosed quote")
	}
}

// TestGitReadOnly checks that the read-only subcommands run without a
// confirmation, and that a non-zero exit code is reported as output.
func TestGitReadOnly(t *testing.T) {
	ws := gitRepo(t)
	tool := NewGit(ws, nil) // nil approve: the write subcommands must refuse
	out, err := call(t, tool, `{"command":"status"}`)
	if err != nil {
		t.Fatalf("git status = %v", err)
	}
	if !strings.Contains(out, "код выхода: 0") {
		t.Errorf("git status = %q", out)
	}
	// A plain directory without a repository: the failure is output, not error.
	plain := newWS(t)
	tool = NewGit(plain, nil)
	out, err = call(t, tool, `{"command":"status"}`)
	if err != nil {
		t.Fatalf("git status outside a repository = %v", err)
	}
	if !strings.Contains(out, "код выхода:") || strings.Contains(out, "код выхода: 0") {
		t.Errorf("git status outside a repository = %q", out)
	}
	// The refusals: an empty command and a broken argument.
	if _, err := call(t, tool, `{"command":""}`); err == nil {
		t.Error("git accepted an empty command")
	}
}

// TestGitWriteApproval checks the write subcommands: without a confirmation
// they refuse, a denied one reports the refusal, and an approved one runs.
func TestGitWriteApproval(t *testing.T) {
	ws := gitRepo(t)
	if err := ws.WriteFile("новый.txt", []byte("текст")); err != nil {
		t.Fatal(err)
	}

	// Without a confirmation the write subcommand refuses.
	tool := NewGit(ws, nil)
	if _, err := call(t, tool, `{"command":"add -A"}`); err == nil || !strings.Contains(err.Error(), "run_command") {
		t.Errorf("git add without a confirmation = %v", err)
	}

	// A denied command reports the refusal and runs nothing.
	tool = NewGit(ws, func(string) (bool, error) { return false, nil })
	out, err := call(t, tool, `{"command":"add -A"}`)
	if err != nil || !strings.Contains(out, "не подтвердил") {
		t.Errorf("git add denied = %q, %v", out, err)
	}

	// An approved command runs. The dialog must carry the full line.
	var asked string
	tool = NewGit(ws, func(command string) (bool, error) { asked = command; return true, nil })
	out, err = call(t, tool, `{"command":"add -A"}`)
	if err != nil || !strings.Contains(out, "код выхода: 0") {
		t.Fatalf("git add approved = %q, %v", out, err)
	}
	if asked != "git add -A" {
		t.Errorf("the dialog carried %q, want the full git line", asked)
	}
}

// TestGitRemoteRefusal checks that the git tool refuses a workspace whose
// commands run on another host.
func TestGitRemoteRefusal(t *testing.T) {
	ws := remoteWS{newWS(t)}
	tool := NewGit(ws, func(string) (bool, error) { return true, nil })
	if _, err := call(t, tool, `{"command":"status"}`); err == nil || !strings.Contains(err.Error(), "удалённой") {
		t.Errorf("git in a remote workspace = %v", err)
	}
}
