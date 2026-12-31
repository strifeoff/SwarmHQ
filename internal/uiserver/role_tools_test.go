package uiserver

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

const sampleRun = "aaaaaaaa-2222-4444-9999-000000000000"

func TestRoleArguments(t *testing.T) {
	for _, target := range []sshTarget{
		{Host: "-oProxyCommand=x", User: "user", Port: 22},
		{Host: "example.invalid", User: "-v", Port: 22},
		{Host: "example.invalid", User: "user", Port: 22, Key: "../other"},
		{Host: "example.invalid", User: "user", Port: 123456},
	} {
		if _, err := target.args(); err == nil {
			t.Fatal("invalid SSH configuration accepted")
		}
	}
	access := roleAccess{SSH: &sshTarget{Host: "example.invalid", User: "tester", Port: 22}, Image: sampleRun}
	tools, err := access.tools()
	if err != nil || len(tools) != 2 {
		t.Fatal(err)
	}
	for _, tool := range tools {
		if _, err := tool.Run(context.Background(), json.RawMessage(`{"command":"echo 1","host":"other"}`)); err == nil {
			t.Fatal("accepted target override")
		}
	}
	t.Setenv("OPENAI_API_KEY", "test-only")
	if strings.Contains(strings.Join(roleEnv("CODEX_HOME"), " "), "OPENAI_API_KEY=") {
		t.Fatal("inherited API key")
	}
}

func TestChatRoleToolsOnlyForThisTurn(t *testing.T) {
	f := newFixture(t, nil, nil).withReplies(
		toolCallEvent("a", "generate_image", `{"invalid":"skip"}`), textEvents("ok"),
		toolCallEvent("b", "generate_image", `{"invalid":"skip"}`), textEvents("ok"))
	for i := 0; i < 2; i++ {
		req := map[string]any{"slot": "chat", "prompt": "test"}
		if i == 0 {
			req["Access"] = roleAccess{Image: sampleRun}
		}
		_, body := f.post(t, "/api/chat", req)
		if _, ok := find(parseSSE(t, body), "done"); !ok {
			t.Fatalf("chat %d: %s", i, body)
		}
	}
	f.provider.mu.Lock()
	defer f.provider.mu.Unlock()
	if len(f.provider.requests) != 4 {
		t.Fatal("unexpected chat calls")
	}
	for i := 1; i <= 3; i += 2 {
		msgs := f.provider.requests[i].Messages
		if strings.Contains(msgs[len(msgs)-1].Content, "проверьте prompt") != (i == 1) {
			t.Fatalf("turn %d: %#v", i, msgs[len(msgs)-1])
		}
	}
}

func TestGeneratedImageScope(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"APPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(key, dir)
	}
	thread := filepath.Join(dir, "generated_images", sampleRun)
	if err := os.MkdirAll(thread, 0700); err != nil {
		t.Fatal(err)
	}
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(thread, "image.png"), pngData.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := generatedPNG(dir, "../"+sampleRun); err == nil {
		t.Fatal("unsafe thread traversal")
	}
	data, err := generatedPNG(dir, sampleRun)
	if err != nil || !bytes.Equal(data, pngData.Bytes()) {
		t.Fatal(err)
	}
	dest, err := imagePath(sampleRun)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(dest, data, 0600); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/role-image/"+sampleRun, nil)
	r.SetPathValue("id", sampleRun)
	w := httptest.NewRecorder()
	serveRoleImage(w, r)
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || !bytes.Equal(w.Body.Bytes(), data) {
		t.Fatal("missing PNG")
	}
}

// Exercise the system client against a loopback-only fake SSH session. No shell is run.
func TestRoleSSHLoopback(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	dir := t.TempDir()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(key, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	identity := filepath.Join(dir, "fixture")
	if err = os.WriteFile(identity, pem.EncodeToMemory(block), 0600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		current, e := user.Current()
		if e != nil {
			t.Fatal(e)
		}
		if out, e := exec.Command("icacls.exe", identity, "/inheritance:r", "/grant:r", "*"+current.Uid+":(F)").CombinedOutput(); e != nil {
			t.Fatal(e, string(out))
		}
	}
	port := listener.Addr().(*net.TCPAddr).Port
	known := filepath.Join(dir, "known_hosts")
	if err = os.WriteFile(known, []byte(fmt.Sprintf("[127.0.0.1]:%d %s", port, ssh.MarshalAuthorizedKey(signer.PublicKey()))), 0600); err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PublicKeyCallback: func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if c.User() == "tester" && bytes.Equal(k.Marshal(), signer.PublicKey().Marshal()) {
			return nil, nil
		}
		return nil, fmt.Errorf("unexpected key")
	}}
	config.AddHostKey(signer)
	go func() {
		raw, e := listener.Accept()
		if e != nil {
			return
		}
		defer raw.Close()
		raw.SetDeadline(time.Now().Add(10 * time.Second))
		conn, chans, requests, e := ssh.NewServerConn(raw, config)
		if e != nil {
			return
		}
		defer conn.Close()
		go ssh.DiscardRequests(requests)
		ch := <-chans
		if ch == nil {
			return
		}
		channel, reqs, e := ch.Accept()
		if e != nil {
			return
		}
		defer channel.Close()
		for req := range reqs {
			var command struct{ Command string }
			if req.Type != "exec" || ssh.Unmarshal(req.Payload, &command) != nil || command.Command != "sh -s" {
				req.Reply(false, nil)
				continue
			}
			req.Reply(true, nil)
			data, _ := io.ReadAll(channel)
			if string(data) == "echo fixture\n" {
				io.WriteString(channel, "fixture success token=mocksecret")
			}
			channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{7}))
			return
		}
	}()
	args, err := (sshTarget{Host: "127.0.0.1", Port: port, User: "tester"}).args()
	if err != nil {
		t.Fatal(err)
	}
	args = append([]string{"-o", "UserKnownHostsFile=\"" + filepath.ToSlash(known) + "\"", "-o", "GlobalKnownHostsFile=none", "-o", "IdentityAgent=none", "-o", "IdentitiesOnly=yes", "-i", identity}, args...)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	text, err := runSSH(ctx, args, "echo fixture")
	if err != nil || !strings.Contains(text, "fixture success") || !strings.Contains(text, "Код выхода 7") || strings.Contains(text, "mocksecret") {
		t.Fatalf("SSH: %s %v", text, err)
	}
}
