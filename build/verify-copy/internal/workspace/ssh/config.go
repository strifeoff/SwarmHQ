// Package sshfs is a workspace.Workspace on a remote host: files are read and
// written through SFTP and commands run there through a shell, so the agent can
// work in a project tree that lives on another machine. Paths follow the same
// sandbox rules as the local workspace: everything stays under the remote
// project root. Authentication is an Ed25519 key from a file or from the ssh
// agent; a password is only ever asked for interactively and never read from a
// configuration file. The package is pure Go and needs no CGO, so it builds for
// every target of scripts/build.sh.
package sshfs

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Defaults of the connection.
const (
	// DefaultConnectTimeout bounds the TCP connect, the SSH handshake, and the
	// SFTP setup.
	DefaultConnectTimeout = 15 * time.Second
	// DefaultTimeout bounds one file operation over SFTP.
	DefaultTimeout = 30 * time.Second
	// DefaultPort is the SSH port used when a target names none.
	DefaultPort = "22"
	// AgentKeyPath in Config.KeyPath selects the ssh agent instead of a key
	// file.
	AgentKeyPath = "agent"
	// AgentSocketEnv names the unix socket of the ssh agent.
	AgentSocketEnv = "SSH_AUTH_SOCK"
)

// Config describes one remote workspace: how to reach the host, which identity
// to use, and where the project tree is.
type Config struct {
	// Host is "host", "host:port", "[v6]:port", or "user@host[:port]".
	Host string
	// User is the SSH account; Host may carry it as "user@host".
	User string
	// KeyPath names a private key file, expected to hold an Ed25519 key. The
	// value "agent", which is also the default, uses the ssh agent named by
	// SSH_AUTH_SOCK.
	KeyPath string
	// Root is the remote project directory the workspace is confined to. An
	// empty value means the home directory of the account. A relative value is
	// resolved against that directory.
	Root string
	// ConnectTimeout bounds the connection; a non-positive value uses
	// DefaultConnectTimeout.
	ConnectTimeout time.Duration
	// Timeout bounds one file operation; a non-positive value uses
	// DefaultTimeout.
	Timeout time.Duration
	// KnownHosts are the known_hosts files holding the host keys. Empty means
	// ~/.ssh/known_hosts.
	KnownHosts []string
	// Password supplies the password of the account when no key was accepted.
	// It is only ever set from an interactive prompt, never from a
	// configuration file, and a nil value means the password is not used at
	// all.
	Password func() (string, error)
	// SkipHostKeyCheck turns off the known_hosts check. It exists for
	// throwaway test hosts; the diagnostics say so out loud.
	SkipHostKeyCheck bool
}

// Target is the parsed address of a remote host.
type Target struct {
	// Host is the host name or address, without a port.
	Host string
	// User is the SSH account.
	User string
	// Port is the SSH port as written, like "22".
	Port string
}

// Address returns the "host:port" the TCP connection is made to, with an IPv6
// address bracketed.
func (t Target) Address() string { return net.JoinHostPort(t.Host, t.Port) }

// String renders the target the way a command line spells it: user@host:port.
func (t Target) String() string {
	if t.User == "" {
		return t.Address()
	}
	return t.User + "@" + t.Address()
}

// ParseTarget reads "[user@]host[:port]" into a Target. defaultUser is used
// when the string carries no user name. A bare IPv6 address is not accepted:
// it must be bracketed, like "[::1]:2222".
func ParseTarget(raw, defaultUser string) (Target, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Target{}, errors.New("workspace: ssh: no host given")
	}
	if strings.ContainsRune(raw, 0) {
		return Target{}, errors.New("workspace: ssh: host contains NUL")
	}
	target := Target{User: strings.TrimSpace(defaultUser), Port: DefaultPort}
	if at := strings.LastIndex(raw, "@"); at >= 0 {
		target.User = strings.TrimSpace(raw[:at])
		raw = raw[at+1:]
		if target.User == "" {
			return Target{}, fmt.Errorf("workspace: ssh: empty user name before @%s", raw)
		}
	}
	host, port, err := splitHostPort(raw)
	if err != nil {
		return Target{}, err
	}
	target.Host = host
	if port != "" {
		target.Port = port
	}
	if err := target.validate(); err != nil {
		return Target{}, err
	}
	return target, nil
}

// splitHostPort reads "host", "host:port", or "[v6]:port" from one string. The
// port is empty when the string carries none.
func splitHostPort(raw string) (host, port string, err error) {
	switch {
	case strings.HasPrefix(raw, "["):
		end := strings.Index(raw, "]")
		if end < 0 {
			return "", "", fmt.Errorf("workspace: ssh: unterminated IPv6 address %q", raw)
		}
		host = raw[1:end]
		rest := raw[end+1:]
		switch {
		case rest == "":
		case strings.HasPrefix(rest, ":"):
			port = rest[1:]
		default:
			return "", "", fmt.Errorf("workspace: ssh: unexpected %q after the IPv6 address in %q", rest, raw)
		}
	case strings.Count(raw, ":") <= 1:
		head, tail, colon := strings.Cut(raw, ":")
		host = head
		if !colon {
			return host, "", nil
		}
		if tail == "" {
			return "", "", fmt.Errorf("workspace: ssh: no port after the colon in %q", raw)
		}
		port = tail
	default:
		return "", "", fmt.Errorf("workspace: ssh: the IPv6 address %q must be written in brackets", raw)
	}
	return host, port, nil
}

// validate checks one target: the host is a name or an address, the user is
// set, and the port is a number.
func (t Target) validate() error {
	if t.Host == "" {
		return errors.New("workspace: ssh: no host given")
	}
	if strings.ContainsAny(t.Host, " \t\r\n/\\?#") {
		return fmt.Errorf("workspace: ssh: %q is not a host name", t.Host)
	}
	if t.User == "" {
		return errors.New("workspace: ssh: no user given: write user@host or set user")
	}
	if strings.ContainsAny(t.User, " \t\r\n@") {
		return fmt.Errorf("workspace: ssh: %q is not a user name", t.User)
	}
	port, err := strconv.Atoi(t.Port)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("workspace: ssh: port %q is not a number between 1 and 65535", t.Port)
	}
	return nil
}

// Validate checks the configuration the way Open does, without connecting: the
// command line uses it to refuse a slot specification that could never work.
func (c Config) Validate() error {
	_, err := c.withDefaults().validate()
	return err
}

// Target returns the host the connection would be made to, and checks the
// configuration on the way.
func (c Config) Target() (Target, error) { return c.withDefaults().validate() }

// withDefaults fills in the timeouts and the default key path.
func (c Config) withDefaults() Config {
	if c.ConnectTimeout <= 0 {
		c.ConnectTimeout = DefaultConnectTimeout
	}
	if c.Timeout <= 0 {
		c.Timeout = DefaultTimeout
	}
	if strings.TrimSpace(c.KeyPath) == "" {
		c.KeyPath = AgentKeyPath
	}
	return c
}

// validate checks the configuration and parses the host. It returns the target
// the connection is made to.
func (c Config) validate() (Target, error) {
	if strings.ContainsRune(c.Host, 0) {
		return Target{}, errors.New("workspace: ssh: host contains NUL")
	}
	if strings.ContainsRune(c.Root, 0) {
		return Target{}, errors.New("workspace: ssh: root contains NUL")
	}
	target, err := ParseTarget(c.Host, c.User)
	if err != nil {
		return Target{}, err
	}
	c.KeyPath = expandHome(strings.TrimSpace(c.KeyPath))
	if key := c.KeyPath; key != "" && !strings.EqualFold(key, AgentKeyPath) {
		info, err := os.Stat(key)
		if err != nil {
			return Target{}, fmt.Errorf("workspace: ssh: key %s: %w", key, err)
		}
		if info.IsDir() {
			return Target{}, fmt.Errorf("workspace: ssh: key %s is a directory", key)
		}
	}
	return target, nil
}

// expandHome replaces a leading "~" with the home directory of the user, so a
// key path can be written the way an ssh configuration spells it.
func expandHome(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(path, "~"), "/"))
}
