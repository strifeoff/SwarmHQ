package network

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"agentum/internal/core"
	"agentum/internal/mesh"
	"agentum/internal/providers/openai"
)

const claudePrefix = mesh.ClaudeCodePrefix
const claudeLogin = "Нужен вход в официальный Claude Code на узле через claude auth login. Проверьте claude auth status и перезапустите Agentum."
const claudeChanged = "Изменился аккаунт Claude Code. Снимите выбор моделей Claude Code, примените и выберите их заново."

var claudeAliases = []string{"sonnet", "opus", "haiku"}
var prepareCLI = func(*exec.Cmd) {}

type cliRunner func(context.Context, []string, []byte, func(io.Reader) error) error
type claudeCLI struct {
	run      cliRunner
	mu       sync.Mutex
	checked  time.Time
	identity string
}

func findClaude() *claudeCLI {
	home, _ := os.UserHomeDir()
	name := "claude"
	if runtime.GOOS == "windows" {
		name = "claude.exe"
	}
	candidates := []string{name}
	if home != "" {
		candidates = append(candidates, filepath.Join(home, ".local", "bin", name))
	}
	if runtime.GOOS == "darwin" {
		candidates = append(candidates, "/opt/homebrew/bin/claude", "/usr/local/bin/claude")
	}
	for _, candidate := range candidates {
		if exe, err := exec.LookPath(candidate); err == nil && filepath.IsAbs(exe) {
			return &claudeCLI{run: claudeRunner(exe)}
		}
	}
	return nil
}

// Run only the locally installed CLI, outside the user's projects. No shell,
// project paths, command flags, server URLs or credentials come from the peer.
func claudeRunner(exe string) cliRunner {
	return func(ctx context.Context, args []string, input []byte, consume func(io.Reader) error) error {
		dir, err := os.MkdirTemp("", "agentum-claude-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		child, cancel := context.WithCancel(ctx)
		defer cancel()
		cmd := exec.CommandContext(child, exe, args...)
		prepareCLI(cmd)
		cmd.Dir = dir
		cmd.WaitDelay = 2 * time.Second
		cmd.Stdin = bytes.NewReader(input)
		for _, kv := range os.Environ() {
			k, _, _ := strings.Cut(kv, "=")
			switch strings.ToUpper(k) {
			case "HOME", "USERPROFILE", "PATH", "APPDATA", "LOCALAPPDATA", "HOMEDRIVE", "HOMEPATH", "SYSTEMROOT", "WINDIR", "COMSPEC", "PATHEXT", "PROGRAMFILES", "PROGRAMFILES(X86)", "TEMP", "TMP", "TMPDIR", "LANG", "LC_ALL", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_GIT_BASH_PATH", "SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS":
				cmd.Env = append(cmd.Env, kv)
			}
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return err
		}
		if err = cmd.Start(); err != nil {
			return err
		}
		if err = consume(stdout); err != nil {
			cancel()
			_ = stdout.Close()
			_ = cmd.Wait()
			return err
		}
		return cmd.Wait()
	}
}

// No extraction of OAuth credentials. Pin the identity reported by the CLI.
// A heartbeat may use a recent status. Always re-check immediately before use.
func (c *claudeCLI) binding(ctx context.Context, fresh bool) string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !fresh && time.Since(c.checked) < time.Minute {
		return c.identity
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var status struct {
		LoggedIn                 bool
		AuthMethod, Email, OrgID string
	}
	err := c.run(ctx, []string{"auth", "status"}, nil, func(r io.Reader) error {
		b, e := io.ReadAll(io.LimitReader(r, 64<<10))
		if e != nil {
			return e
		}
		return json.Unmarshal(b, &status)
	})
	c.identity = ""
	c.checked = time.Now()
	if err == nil && status.LoggedIn && status.AuthMethod == "claude.ai" && strings.TrimSpace(status.Email) != "" {
		c.identity = fmt.Sprintf("claude:%x", sha256.Sum256([]byte(strings.ToLower(status.Email)+"\x00"+status.OrgID)))
	}
	return c.identity
}

type claudeSession struct {
	cli     *claudeCLI
	binding string
}

func (c claudeSession) Generate(ctx context.Context, model string, msgs []core.Message, tools []core.ToolSpec, _ openai.Sampling, emit func(core.StreamEvent) error, usage func(openai.Usage)) error {
	if !slices.Contains(claudeAliases, model) {
		return errors.New("неизвестная модель Claude Code")
	}
	for _, msg := range msgs {
		if len(msg.Images) != 0 {
			return errors.New("Claude Code не принимает изображения")
		}
	}
	if c.binding == "" || c.cli.binding(ctx, true) != c.binding {
		return errors.New(claudeLogin)
	}
	system := "You answer a chat transcript supplied as a JSON array. Follow its system instructions and answer the last request in the requested format. No local actions or tools are available."
	var input any = msgs
	var bridge *claudeBridge
	if len(tools) != 0 {
		system = claudeToolPrompt
		bridge = &claudeBridge{marker: "CALL_" + mesh.ID()[:12], tools: tools, emit: emit}
		input = map[string]any{"messages": msgs, "tools": tools, "call_marker": bridge.marker}
	}
	history, err := json.Marshal(input)
	if err != nil {
		return err
	}
	args := []string{"-p", "--restricted", "--disable-slash-commands", "--tools", "", "--strict-mcp-config", "--disallowedTools", "mcp__*", "--no-session-persistence", "--max-turns", "1", "--output-format", "stream-json", "--verbose", "--include-partial-messages", "--model", model, "--system-prompt", system}
	forward := emit
	if bridge != nil {
		forward = bridge.receive
	}
	err = c.cli.run(ctx, args, history, func(r io.Reader) error { return claudeStream(r, forward, usage) })
	// A partial response, failed CLI process or cancelled job can never request execution.
	if err != nil || bridge == nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return bridge.finish()
}

// Only forward visible text. CLI system metadata, thinking and tool events stay local.
func claudeStream(r io.Reader, emit func(core.StreamEvent) error, usage func(openai.Usage)) error {
	scan := bufio.NewScanner(r)
	scan.Buffer(make([]byte, 64<<10), mesh.MaxReply)
	done, size := false, 0
	for scan.Scan() {
		var ev struct {
			Type, Subtype, Result string
			Error                 bool `json:"is_error"`
			Event                 struct {
				Type  string
				Delta struct{ Type, Text string }
			}
			Usage struct {
				Input  int `json:"input_tokens"`
				Output int `json:"output_tokens"`
				Read   int `json:"cache_read_input_tokens"`
				Write  int `json:"cache_creation_input_tokens"`
			}
		}
		if len(bytes.TrimSpace(scan.Bytes())) == 0 {
			continue
		}
		if json.Unmarshal(scan.Bytes(), &ev) != nil {
			return errors.New("некорректный поток Claude Code")
		}
		if done {
			continue
		}
		text := ""
		switch ev.Type {
		case "stream_event":
			if ev.Event.Type == "content_block_delta" && ev.Event.Delta.Type == "text_delta" {
				text = ev.Event.Delta.Text
			}
		case "result":
			if ev.Error || ev.Subtype != "success" {
				return errors.New("Claude Code не завершил запрос")
			}
			if size == 0 {
				text = ev.Result
			}
			if usage != nil {
				usage(openai.Usage{PromptTokens: ev.Usage.Input + ev.Usage.Read + ev.Usage.Write, CompletionTokens: ev.Usage.Output})
			}
			done = true
		}
		if text != "" {
			size += len(text)
			if size > mesh.MaxReply {
				return errors.New("слишком большой ответ Claude Code")
			}
			if err := emit(core.StreamEvent{Kind: core.EventText, Text: text}); err != nil {
				return err
			}
		}
	}
	if err := scan.Err(); err != nil {
		return err
	}
	if !done || size == 0 {
		return io.ErrUnexpectedEOF
	}
	return emit(core.StreamEvent{Kind: core.EventDone, FinishReason: "stop"})
}
