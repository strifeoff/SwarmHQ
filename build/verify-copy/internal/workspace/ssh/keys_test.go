package sshfs

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// testKeyFile writes an Ed25519 key without a passphrase and returns its path.
func testKeyFile(t *testing.T) string {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(private, "agentum test")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFileSignerReadsAnEd25519Key(t *testing.T) {
	path := testKeyFile(t)
	signer, id, err := fileSigner(path)
	if err != nil {
		t.Fatal(err)
	}
	if id.Method != "ssh-ed25519" {
		t.Errorf("identity method = %q, want ssh-ed25519", id.Method)
	}
	if id.Source != path {
		t.Errorf("identity source = %q, want %q", id.Source, path)
	}
	if !strings.HasPrefix(id.Fingerprint, "SHA256:") {
		t.Errorf("identity fingerprint = %q, want a SHA256 fingerprint", id.Fingerprint)
	}
	if want := "ssh-ed25519 " + id.Fingerprint + " (" + path + ")"; id.String() != want {
		t.Errorf("identity String() = %q, want %q", id.String(), want)
	}
	// The signer really signs, and its public key checks the signature.
	data := []byte("проверка подписи")
	signature, err := signer.Sign(rand.Reader, data)
	if err != nil {
		t.Fatal(err)
	}
	if err := signer.PublicKey().Verify(data, signature); err != nil {
		t.Errorf("the signature does not verify: %v", err)
	}
}

func TestFileSignerRejectsWhatItCannotRead(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "net")
	if _, _, err := fileSigner(missing); err == nil || !strings.Contains(err.Error(), "key") {
		t.Errorf("fileSigner(missing) = %v, want an error about the key", err)
	}
	garbage := filepath.Join(dir, "garbage")
	if err := os.WriteFile(garbage, []byte("не ключ"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fileSigner(garbage); err == nil {
		t.Error("fileSigner accepted a file that is not a key")
	}
	encrypted := filepath.Join(dir, "encrypted")
	block := pem.EncodeToMemory(&pem.Block{
		Type:    "RSA PRIVATE KEY",
		Headers: map[string]string{"DEK-Info": "AES-128-CBC,00112233"},
		Bytes:   []byte("шифрограмма"),
	})
	if err := os.WriteFile(encrypted, block, 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := fileSigner(encrypted)
	if err == nil || !strings.Contains(err.Error(), "encrypted") {
		t.Errorf("fileSigner(encrypted) = %v, want an error about the passphrase", err)
	}
}

func TestDialAgentReportsWhatIsMissing(t *testing.T) {
	t.Setenv(AgentSocketEnv, "")
	_, err := dialAgent()
	if err == nil || !strings.Contains(err.Error(), AgentSocketEnv) {
		t.Errorf("dialAgent() without a socket = %v, want an error naming %s", err, AgentSocketEnv)
	}
	t.Setenv(AgentSocketEnv, filepath.Join(t.TempDir(), "net.sock"))
	if _, err := dialAgent(); err == nil {
		t.Error("dialAgent accepted a socket that does not exist")
	}
}

func TestAuthOffersTheKeyAndTheInteractivePassword(t *testing.T) {
	path := testKeyFile(t)
	cfg := Config{KeyPath: path, Password: func() (string, error) { return "sekretnyj", nil }}
	methods, ids, closers, err := cfg.auth()
	if err != nil {
		t.Fatal(err)
	}
	if len(methods) != 2 {
		t.Errorf("auth() offered %d methods, want the key and the password", len(methods))
	}
	if len(ids) != 2 || ids[0].Method != "ssh-ed25519" || ids[1].Method != "" {
		t.Errorf("auth() identities = %+v, want the key and a password", ids)
	}
	if ids[1].String() != "password" {
		t.Errorf("the password identity reads %q", ids[1].String())
	}
	if len(closers) != 0 {
		t.Errorf("auth() kept %d connections open, want none for a key file", len(closers))
	}
}

func TestAuthWithoutAPasswordOffersOnlyTheKey(t *testing.T) {
	cfg := Config{KeyPath: testKeyFile(t)}
	methods, ids, _, err := cfg.auth()
	if err != nil {
		t.Fatal(err)
	}
	if len(methods) != 1 || len(ids) != 1 {
		t.Errorf("auth() = %d methods, %d identities, want one of each", len(methods), len(ids))
	}
}

func TestAuthNeedsTheAgentWhenNoKeyIsGiven(t *testing.T) {
	t.Setenv(AgentSocketEnv, "")
	cfg := Config{KeyPath: AgentKeyPath}
	_, _, _, err := cfg.auth()
	if err == nil || !strings.Contains(err.Error(), AgentSocketEnv) {
		t.Errorf("auth() = %v, want an error naming %s", err, AgentSocketEnv)
	}
}
