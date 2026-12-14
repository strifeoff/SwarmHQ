package sshfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

func TestOpenRejectsAnIncompleteConfiguration(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
		want string
	}{
		{"no host", Config{}, "no host given"},
		{"no user", Config{Host: "example.com"}, "no user given"},
		{"bad port", Config{Host: "example.com:0", User: "u"}, "port"},
		{"missing key", Config{Host: "example.com", User: "u", KeyPath: filepath.Join(t.TempDir(), "net")}, "key"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := Open(context.Background(), test.cfg)
			if err == nil {
				t.Fatalf("Open(%+v) succeeded", test.cfg)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Errorf("Open() error = %q, want it to mention %q", err, test.want)
			}
		})
	}
}

func TestOpenReportsAnUnreachableHost(t *testing.T) {
	// Port 1 on the loopback interface refuses a connection at once.
	cfg := Config{
		Host:             "127.0.0.1:1",
		User:             "alice",
		KeyPath:          testKeyFile(t),
		SkipHostKeyCheck: true,
		ConnectTimeout:   2 * time.Second,
	}
	_, err := Open(context.Background(), cfg)
	if err == nil {
		t.Fatal("Open reached a host that is not listening")
	}
	if !strings.Contains(err.Error(), "127.0.0.1:1") {
		t.Errorf("Open() error = %q, want it to name the address", err)
	}
}

func TestRootFallsBackToTheConfiguredRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	ws := &Workspace{cfg: Config{Root: "~/proj"}}
	if got, want := ws.Root(), filepath.Join(home, "proj"); got != want {
		t.Errorf("Root() = %q, want %q", got, want)
	}
}

func TestBrokenReportsOnlyLostConnections(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"no such file", errors.New("sftp: no such file"), false},
		{"permission", errors.New("sftp: permission denied"), false},
		{"timeout", fmt.Errorf("workspace: read a.txt: did not finish in 1s"), false},
		{"EOF", io.EOF, true},
		{"unexpected EOF", io.ErrUnexpectedEOF, true},
		{"closed pipe", io.ErrClosedPipe, true},
		{"closed network", net.ErrClosed, true},
		{"wrapped EOF", fmt.Errorf("workspace: read a.txt: %w", io.EOF), true},
		{"sftp connection lost", &sftp.StatusError{Code: uint32(sftp.ErrSSHFxConnectionLost)}, true},
		{"sftp no connection", &sftp.StatusError{Code: uint32(sftp.ErrSSHFxNoConnection)}, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := broken(test.err); got != test.want {
				t.Errorf("broken(%v) = %v, want %v", test.err, got, test.want)
			}
		})
	}
}

func TestReasonNamesTheCause(t *testing.T) {
	err := fmt.Errorf("wrapper: %w", fmt.Errorf("inner: %w", io.EOF))
	if got := reason(err); got != "EOF" {
		t.Errorf("reason() = %q, want the innermost cause", got)
	}
}

func TestDiagnosticsProbesTheWorkspace(t *testing.T) {
	fs := newFakeFS()
	ws := &Workspace{cfg: Config{Timeout: time.Second}.withDefaults()}
	ws.dial = func(context.Context) (*remote, error) {
		return &remote{
			conn:  &fakeConn{sessions: []*fakeSession{{output: "agentum"}}},
			files: fs,
			root:  testRoot,
			home:  "/home/user",
		}, nil
	}
	ws.target = Target{Host: "host", User: "alice", Port: "2222"}
	ws.hostKeys = "known_hosts: /home/alice/.ssh/known_hosts"
	// One operation first, so the report describes a connection that exists;
	// it also fills in what the connection reported.
	if _, err := ws.Stat("."); err != nil {
		t.Fatal(err)
	}
	ws.seen = connection{
		server:   "SSH-2.0-OpenSSH_9.2",
		home:     "/home/alice",
		ids:      []identity{{Method: "ssh-ed25519", Source: agentSource, Fingerprint: "SHA256:test"}},
		password: true,
	}

	report := ws.Diagnostics(context.Background())
	if report.Target != "alice@host:2222" {
		t.Errorf("Target = %q, want user@host:port", report.Target)
	}
	if report.Server != "SSH-2.0-OpenSSH_9.2" || report.Home != "/home/alice" {
		t.Errorf("the report lost the connection details: %+v", report)
	}
	if report.Root != testRoot {
		t.Errorf("Root = %q, want %q", report.Root, testRoot)
	}
	if len(report.Identities) != 1 || report.Identities[0] == "" {
		t.Errorf("Identities = %v", report.Identities)
	}
	if !report.Password {
		t.Error("the report does not say the password was used")
	}
	if report.Commands != "ok" {
		t.Errorf("Commands = %q, want the command probe to pass", report.Commands)
	}
	if report.Sandbox != "ok" {
		t.Errorf("Sandbox = %q, want the file round trip to pass", report.Sandbox)
	}
	// The probe left nothing behind in the project root.
	if left := fs.children(testRoot); len(left) != 2 {
		t.Errorf("the sandbox probe left files behind: %v", left)
	}
}

func TestDiagnosticsReportsAFailingProbe(t *testing.T) {
	broken := newFakeFS()
	broken.fail = errors.New("sftp: permission denied")
	ws := &Workspace{cfg: Config{Timeout: time.Second}.withDefaults()}
	ws.dial = func(context.Context) (*remote, error) {
		return &remote{conn: &fakeConn{sessions: []*fakeSession{{code: 127, output: "sh: not found"}}}, files: broken, root: testRoot}, nil
	}
	report := ws.Diagnostics(context.Background())
	if !strings.Contains(report.Commands, "exit 127") {
		t.Errorf("Commands = %q, want the failing exit code", report.Commands)
	}
	if report.Sandbox == "ok" {
		t.Error("Sandbox = ok, want the report to say the probe failed")
	}
}
