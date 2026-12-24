package sshfs

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseTarget(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		user string
		want Target
	}{
		{"host with a default user", "example.com", "alice", Target{Host: "example.com", User: "alice", Port: "22"}},
		{"host with a port", "example.com:2222", "alice", Target{Host: "example.com", User: "alice", Port: "2222"}},
		{"user in the target", "bob@example.com", "alice", Target{Host: "example.com", User: "bob", Port: "22"}},
		{"user with a port", "bob@example.com:2200", "", Target{Host: "example.com", User: "bob", Port: "2200"}},
		{"bracketed ipv6", "[::1]", "alice", Target{Host: "::1", User: "alice", Port: "22"}},
		{"bracketed ipv6 with a port", "[fe80::1]:2200", "u", Target{Host: "fe80::1", User: "u", Port: "2200"}},
		{"surrounding spaces", "  example.com ", "alice", Target{Host: "example.com", User: "alice", Port: "22"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := ParseTarget(test.raw, test.user)
			if err != nil {
				t.Fatalf("ParseTarget(%q, %q) = %v", test.raw, test.user, err)
			}
			if got != test.want {
				t.Errorf("ParseTarget(%q, %q) = %+v, want %+v", test.raw, test.user, got, test.want)
			}
			if want := net.JoinHostPort(test.want.Host, test.want.Port); got.Address() != want {
				t.Errorf("Address() = %q, want %q", got.Address(), want)
			}
			if want := test.want.User + "@" + net.JoinHostPort(test.want.Host, test.want.Port); got.String() != want {
				t.Errorf("String() = %q, want %q", got.String(), want)
			}
		})
	}
}

func TestParseTargetRejectsBadTargets(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		user string
		want string
	}{
		{"empty", " ", "alice", "no host given"},
		{"no user", "example.com", "", "no user given"},
		{"empty user before at", "@example.com", "", "empty user name"},
		{"at in the user", "a@b@example.com", "", "not a user name"},
		{"empty port", "example.com:", "alice", "port"},
		{"port out of range", "example.com:0", "alice", "port"},
		{"port too large", "example.com:70000", "alice", "port"},
		{"port not a number", "example.com:http", "alice", "port"},
		{"path in the host", "example.com/srv", "alice", "not a host name"},
		{"space in the host", "exam ple", "alice", "not a host name"},
		{"unterminated ipv6", "[::1", "alice", "unterminated"},
		{"text after ipv6", "[::1]x", "alice", "unexpected"},
		{"bare ipv6", "::1", "alice", "brackets"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := ParseTarget(test.raw, test.user)
			if err == nil {
				t.Fatalf("ParseTarget(%q, %q) accepted the target", test.raw, test.user)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Errorf("ParseTarget(%q) error = %q, want it to mention %q", test.raw, err, test.want)
			}
		})
	}
}

func TestWithDefaults(t *testing.T) {
	got := Config{}.withDefaults()
	if got.ConnectTimeout != DefaultConnectTimeout || got.Timeout != DefaultTimeout {
		t.Errorf("withDefaults() = %v/%v, want %v/%v", got.ConnectTimeout, got.Timeout, DefaultConnectTimeout, DefaultTimeout)
	}
	if got.KeyPath != AgentKeyPath {
		t.Errorf("withDefaults() key path = %q, want %q", got.KeyPath, AgentKeyPath)
	}
	kept := Config{ConnectTimeout: time.Second, Timeout: 2 * time.Second, KeyPath: "/tmp/id_ed25519"}.withDefaults()
	if kept.ConnectTimeout != time.Second || kept.Timeout != 2*time.Second || kept.KeyPath != "/tmp/id_ed25519" {
		t.Errorf("withDefaults() changed what was set: %+v", kept)
	}
}

func TestConfigValidate(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(key, []byte("не ключ"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		cfg  Config
		want string
	}{
		{"agent", Config{Host: "example.com", User: "alice"}, ""},
		{"key file", Config{Host: "example.com", User: "alice", KeyPath: key}, ""},
		{"missing key", Config{Host: "example.com", User: "alice", KeyPath: filepath.Join(dir, "нет")}, "key "},
		{"key is a directory", Config{Host: "example.com", User: "alice", KeyPath: dir}, "is a directory"},
		{"host with NUL", Config{Host: "exa\x00mple.com", User: "alice"}, "host contains NUL"},
		{"root with NUL", Config{Host: "example.com", User: "alice", Root: "/srv\x00"}, "root contains NUL"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := test.cfg.validate()
			if test.want == "" {
				if err != nil {
					t.Fatalf("validate() = %v, want no error", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("validate() accepted %+v", test.cfg)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Errorf("validate() error = %q, want it to mention %q", err, test.want)
			}
		})
	}
}

func TestExpandHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if got := expandHome("~"); got != home {
		t.Errorf("expandHome(~) = %q, want %q", got, home)
	}
	if got, want := expandHome("~/keys/id_ed25519"), filepath.Join(home, "keys/id_ed25519"); got != want {
		t.Errorf("expandHome(~/keys/id_ed25519) = %q, want %q", got, want)
	}
	if got := expandHome("/etc/ssh/id"); got != "/etc/ssh/id" {
		t.Errorf("expandHome kept an absolute path wrong: %q", got)
	}
	if got := expandHome("keys/id"); got != "keys/id" {
		t.Errorf("expandHome kept a relative path wrong: %q", got)
	}
}
