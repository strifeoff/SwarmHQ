package sshfs

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// knownHostsFile writes one known_hosts entry for a fresh key and returns the
// path of the file and the public key.
func knownHostsFile(t *testing.T, address string) (string, ssh.PublicKey) {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public, err := ssh.NewPublicKey(private.Public())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "known_hosts")
	body := knownhosts.Line([]string{address}, public) + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path, public
}

func TestHostKeyPolicySkipsTheCheckWhenAsked(t *testing.T) {
	policy, err := hostKeyPolicy(Config{SkipHostKeyCheck: true}, Target{Host: "host", User: "u", Port: "22"})
	if err != nil {
		t.Fatal(err)
	}
	if policy.describe != "check skipped" {
		t.Errorf("describe = %q, want the diagnostics to say the check is skipped", policy.describe)
	}
	if err := policy.callback("host:22", nil, nil); err != nil {
		t.Errorf("the skipped check returned %v", err)
	}
}

func TestHostKeyPolicyNeedsAReadableKnownHosts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	target := Target{Host: "host", User: "u", Port: "22"}

	_, err := hostKeyPolicy(Config{}, target)
	if err == nil || !strings.Contains(err.Error(), "ssh-keyscan") {
		t.Errorf("hostKeyPolicy() without a known_hosts = %v, want the ssh-keyscan hint", err)
	}
	missing := filepath.Join(home, "known_hosts")
	_, err = hostKeyPolicy(Config{KnownHosts: []string{missing}}, target)
	if err == nil || !strings.Contains(err.Error(), "ssh-keyscan") {
		t.Errorf("hostKeyPolicy() with a missing file = %v, want the ssh-keyscan hint", err)
	}
}

func TestHostKeyPolicyChecksTheKey(t *testing.T) {
	const address = "[host]:2222"
	path, public := knownHostsFile(t, address)
	policy, err := hostKeyPolicy(Config{KnownHosts: []string{path}}, Target{Host: "host", User: "u", Port: "2222"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(policy.describe, path) {
		t.Errorf("describe = %q, want it to name %s", policy.describe, path)
	}
	remote := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 2222}
	if err := policy.callback("host:2222", remote, public); err != nil {
		t.Errorf("the known key was refused: %v", err)
	}

	// Another key for the same host is a mismatch.
	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherPublic, err := ssh.NewPublicKey(other.Public())
	if err != nil {
		t.Fatal(err)
	}
	err = policy.callback("host:2222", remote, otherPublic)
	if err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Errorf("a changed host key = %v, want a mismatch", err)
	}
	if !strings.Contains(err.Error(), "SHA256:") {
		t.Errorf("the mismatch does not show the fingerprint: %v", err)
	}

	// A host that is not in the file at all says how to add it.
	otherPolicy, otherErr := hostKeyPolicy(Config{KnownHosts: []string{path}}, Target{Host: "other", User: "u", Port: "2222"})
	if otherErr != nil {
		t.Fatal(otherErr)
	}
	err = otherPolicy.callback("other:2222", remote, public)
	if err == nil || !strings.Contains(err.Error(), "is not in known_hosts") {
		t.Errorf("an unknown host = %v, want the hint to add the key", err)
	}
}
