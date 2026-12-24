//go:build ssh_integration

// This file holds the integration test of the SSH workspace: unlike the other
// tests of the package it talks to a real host, so it is built only with the
// ssh_integration tag and never runs in an ordinary `go test ./...`.
//
// How to run it against a throwaway container:
//
//	docker build -t agentum-sshd -f - . <<'DOCKER'
//	FROM alpine:3.20
//	RUN apk add --no-cache openssh-server \
//	 && ssh-keygen -A \
//	 && echo 'root:agentum' | chpasswd \
//	 && sed -i 's/^#\?PermitRootLogin.*/PermitRootLogin yes/' /etc/ssh/sshd_config \
//	 && mkdir -p /srv/agentum
//	CMD ["/usr/sbin/sshd", "-D", "-e"]
//	DOCKER
//	docker run -d --rm --name agentum-sshd -p 127.0.0.1:2222:22 agentum-sshd
//	# Put the public part of the key in the container first:
//	docker exec agentum-sshd sh -c 'mkdir -p /root/.ssh && chmod 700 /root/.ssh'
//	cat ~/.ssh/id_ed25519.pub | docker exec -i agentum-sshd sh -c 'cat >> /root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys'
//
//	AGENTUM_SSH_TARGET=root@127.0.0.1:2222 \
//	AGENTUM_SSH_KEY=$HOME/.ssh/id_ed25519 \
//	AGENTUM_SSH_ROOT=/srv/agentum \
//	AGENTUM_SSH_KNOWN_HOSTS=1 \
//	  sh scripts/go.sh test -tags ssh_integration -v ./internal/workspace/ssh/
//	docker rm -f agentum-sshd
//
// Any test host works as well: AGENTUM_SSH_TARGET is "user@host[:port]",
// AGENTUM_SSH_KEY is a key file or "agent", AGENTUM_SSH_ROOT is the project
// directory (empty means the home directory), AGENTUM_SSH_KNOWN_HOSTS=1 turns
// off the known_hosts check for a host that is not in the file yet. Without
// AGENTUM_SSH_TARGET the test skips.
package sshfs

import (
	"context"
	"fmt"
	"os"
	"path"
	"strings"
	"testing"
	"time"
)

// config reads the environment of the integration test.
func config(t *testing.T) Config {
	t.Helper()
	target := strings.TrimSpace(os.Getenv("AGENTUM_SSH_TARGET"))
	if target == "" {
		t.Skip("set AGENTUM_SSH_TARGET to run the SSH integration test")
	}
	cfg := Config{
		Host:    target,
		KeyPath: strings.TrimSpace(os.Getenv("AGENTUM_SSH_KEY")),
		Root:    strings.TrimSpace(os.Getenv("AGENTUM_SSH_ROOT")),
		Timeout: 30 * time.Second,
		// A password is only ever asked for interactively, never from a file.
		Password: nil,
		// A host that is not in known_hosts yet can be checked anyway.
		SkipHostKeyCheck: os.Getenv("AGENTUM_SSH_KNOWN_HOSTS") == "1",
	}
	if cfg.KeyPath == "" {
		cfg.KeyPath = AgentKeyPath
	}
	return cfg
}

func TestSSHIntegration(t *testing.T) {
	cfg := config(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	ws, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("Open(%s) = %v", cfg.Host, err)
	}
	defer ws.Close()

	root := ws.Root()
	if root == "" {
		t.Fatal("the workspace has no root")
	}
	t.Logf("host %s, project root %s", cfg.Host, root)

	// The diagnostics are what /connect prints: both probes must pass.
	report := ws.Diagnostics(ctx)
	if report.Commands != "ok" {
		t.Errorf("command probe = %q, want ok", report.Commands)
	}
	if report.Sandbox != "ok" {
		t.Errorf("sandbox probe = %q, want ok", report.Sandbox)
	}
	if report.Root != root {
		t.Errorf("the report root %q differs from Root() %q", report.Root, root)
	}
	t.Logf("server %s, home %s, identities %v", report.Server, report.Home, report.Identities)

	// A file round trip inside the root.
	name := fmt.Sprintf("agentum-integration-%d.txt", time.Now().UnixNano())
	body := []byte("привет с удалённого хоста\n")
	if err := ws.WriteFile(name, body); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ws.Remove(name) }()

	data, err := ws.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(body) {
		t.Errorf("ReadFile = %q, want %q", data, body)
	}
	entry, err := ws.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	if entry.Path != name || entry.Name != path.Base(name) || entry.Dir || entry.Size != int64(len(body)) {
		t.Errorf("Stat = %+v", entry)
	}
	entries, err := ws.ListDir(".")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range entries {
		if item.Name == path.Base(name) {
			found = true
		}
	}
	if !found {
		t.Errorf("ListDir does not list the file: %v", entries)
	}

	// Commands run on the remote host, in the project root.
	var out strings.Builder
	code, err := ws.Run(ctx, "pwd", &out)
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 {
		t.Errorf("pwd exited with %d", code)
	}
	if got := strings.TrimSpace(out.String()); path.Clean(got) != path.Clean(root) {
		t.Errorf("pwd = %q, want the project root %q", got, root)
	}
	out.Reset()
	code, err = ws.Run(ctx, "exit 7", &out)
	if err != nil {
		t.Fatal(err)
	}
	if code != 7 {
		t.Errorf("exit 7 reported the code %d", code)
	}

	// The sandbox holds: nothing leaves the project root.
	for _, bad := range []string{"../outside.txt", "/etc/passwd"} {
		if _, err := ws.ReadFile(bad); err == nil {
			t.Errorf("ReadFile(%q) succeeded outside the root", bad)
		}
		if err := ws.WriteFile(bad, []byte("x")); err == nil {
			t.Errorf("WriteFile(%q) succeeded outside the root", bad)
		}
	}
	if err := ws.Remove(name); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.Stat(name); err == nil {
		t.Error("the file is still there after Remove")
	}
}
