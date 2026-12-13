// This file decides how the host key of a server is checked. The check is the
// known_hosts file the user already has, so a changed or unknown key stops the
// connection with an error that says what to do about it.
package sshfs

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// hostKeys is how the host key of one server is checked, together with the
// short line the diagnostics report about it.
type hostKeys struct {
	callback ssh.HostKeyCallback
	// describe names the source of the keys or why they are not checked.
	describe string
}

// hostKeyPolicy builds the check for one configuration.
func hostKeyPolicy(cfg Config, target Target) (hostKeys, error) {
	if cfg.SkipHostKeyCheck {
		return hostKeys{callback: ssh.InsecureIgnoreHostKey(), describe: "check skipped"}, nil
	}
	files := cfg.KnownHosts
	if len(files) == 0 {
		home, err := os.UserHomeDir()
		if err != nil {
			return hostKeys{}, fmt.Errorf("workspace: ssh: cannot locate known_hosts: %w", err)
		}
		files = []string{filepath.Join(home, ".ssh", "known_hosts")}
	}
	inner, err := knownhosts.New(files...)
	if err != nil {
		return hostKeys{}, fmt.Errorf("workspace: ssh: cannot read known_hosts (%s): %w; add the host key with: ssh-keyscan -H %s >> %s",
			strings.Join(files, ", "), err, target.Host, files[0])
	}
	return hostKeys{callback: checked(target, inner, files), describe: "known_hosts: " + strings.Join(files, ", ")}, nil
}

// checked wraps the known_hosts check so that a missing key, a changed key, and
// a revoked certificate each say what to do about it.
func checked(target Target, inner ssh.HostKeyCallback, files []string) ssh.HostKeyCallback {
	return func(_ string, remote net.Addr, key ssh.PublicKey) error {
		err := inner(target.Address(), remote, key)
		if err == nil {
			return nil
		}
		fingerprint := ssh.FingerprintSHA256(key)
		var unknown *knownhosts.KeyError
		if errors.As(err, &unknown) && len(unknown.Want) == 0 {
			return fmt.Errorf("workspace: ssh: the host key of %s is not in known_hosts; add it with: ssh-keyscan -H %s >> %s (fingerprint %s)",
				target.Address(), target.Host, files[0], fingerprint)
		}
		return fmt.Errorf("workspace: ssh: the host key of %s does not match known_hosts (fingerprint %s): %w",
			target.Address(), fingerprint, err)
	}
}
