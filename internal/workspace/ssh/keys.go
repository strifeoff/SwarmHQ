package sshfs

import (
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// identity describes one authentication method offered to the server. It is
// what the diagnostics report about a connection.
type identity struct {
	// Method is the key type, like "ed25519".
	Method string
	// Source names where the key came from: the ssh agent or a key file.
	Source string
	// Fingerprint is the SHA256 fingerprint of the public key.
	Fingerprint string
}

// String renders the identity as one readable line.
func (i identity) String() string {
	if i.Method == "" {
		return "password"
	}
	return fmt.Sprintf("%s %s (%s)", i.Method, i.Fingerprint, i.Source)
}

// agentSource marks the identities that came from the ssh agent.
const agentSource = "agent"

// auth builds the authentication methods of the configuration: the keys first,
// the interactive password last, so a working key never has to compete with a
// password. It also returns the identities for the diagnostics and the
// connections the authentication opened, which the caller keeps alive and closes
// with the connection that used them.
func (c Config) auth() ([]ssh.AuthMethod, []identity, []io.Closer, error) {
	var methods []ssh.AuthMethod
	var ids []identity
	var closers []io.Closer
	key := strings.TrimSpace(c.KeyPath)
	if key == "" {
		key = AgentKeyPath
	}
	if strings.EqualFold(key, AgentKeyPath) {
		client, err := dialAgent()
		if err != nil {
			return nil, nil, nil, err
		}
		closers = append(closers, client.conn)
		for _, signer := range client.signers {
			methods = append(methods, ssh.PublicKeys(signer))
			public := signer.PublicKey()
			ids = append(ids, identity{Method: public.Type(), Source: agentSource, Fingerprint: ssh.FingerprintSHA256(public)})
		}
	} else {
		signer, id, err := fileSigner(key)
		if err != nil {
			return nil, nil, nil, err
		}
		methods = append(methods, ssh.PublicKeys(signer))
		ids = append(ids, id)
	}
	if c.Password != nil {
		ids = append(ids, identity{})
		methods = append(methods, ssh.PasswordCallback(func() (string, error) {
			password, err := c.Password()
			if err != nil {
				return "", fmt.Errorf("workspace: ssh: password: %w", err)
			}
			if strings.TrimSpace(password) == "" {
				return "", errors.New("workspace: ssh: empty password")
			}
			return password, nil
		}))
	}
	if len(methods) == 0 {
		return nil, nil, nil, errors.New("workspace: ssh: no authentication method is available")
	}
	return methods, ids, closers, nil
}

// fileSigner reads a private key file and returns a signer for it together with
// the identity the diagnostics report. An Ed25519 key is what the project uses;
// any key type the ssh package can read is accepted.
func fileSigner(path string) (ssh.Signer, identity, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, identity{}, fmt.Errorf("workspace: ssh: key %s: %w", path, err)
	}
	key, err := ssh.ParseRawPrivateKey(data)
	if err != nil {
		if encryptedKey(data) {
			return nil, identity{}, fmt.Errorf("workspace: ssh: key %s is encrypted: use a key without a passphrase or the ssh agent", path)
		}
		return nil, identity{}, fmt.Errorf("workspace: ssh: key %s: %w", path, err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		return nil, identity{}, fmt.Errorf("workspace: ssh: key %s: %w", path, err)
	}
	public := signer.PublicKey()
	return signer, identity{Method: public.Type(), Source: path, Fingerprint: ssh.FingerprintSHA256(public)}, nil
}

// encryptedKey reports whether the key data is a passphrase-protected PEM
// block, which cannot be read without the passphrase.
func encryptedKey(data []byte) bool {
	block, _ := pem.Decode(data)
	return block != nil && block.Headers["DEK-Info"] != ""
}

// agentConn is one connection to the ssh agent, with its keys loaded.
type agentConn struct {
	conn    net.Conn
	signers []ssh.Signer
}

// dialAgent loads the keys of the ssh agent named by SSH_AUTH_SOCK. The
// connection stays open for as long as the signers are used.
func dialAgent() (*agentConn, error) {
	socket := strings.TrimSpace(os.Getenv(AgentSocketEnv))
	if socket == "" {
		return nil, fmt.Errorf("workspace: ssh: no ssh agent: set %s or point keyPath at a key file", AgentSocketEnv)
	}
	conn, err := net.Dial("unix", socket)
	if err != nil {
		return nil, fmt.Errorf("workspace: ssh: agent %s: %w", socket, err)
	}
	client := agent.NewClient(conn)
	signers, err := client.Signers()
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("workspace: ssh: agent %s: %w", socket, err)
	}
	if len(signers) == 0 {
		_ = conn.Close()
		return nil, fmt.Errorf("workspace: ssh: the agent %s holds no keys", socket)
	}
	return &agentConn{conn: conn, signers: signers}, nil
}
