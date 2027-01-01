// Package devloop runs fixed verification recipes in a fresh project copy.
// Project scripts execute as the local user, subject to per-job consent.
package devloop

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type Step struct {
	Name       string
	Output     string `json:",omitempty"`
	Status     string
	Code       int
	DurationMS int64
}
type Result struct {
	Steps   []Step
	Passed  bool
	Blocked bool
}

type runner struct {
	ctx    context.Context
	dir    string
	result Result
	notify func(Step)
}

var ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
var sensitive = regexp.MustCompile(`(?i)(bearer\s+|(?:token|secret|password|api[_-]?key)\s*[:=]\s*["']?|://[^/\s:]+:)[^@\s"',;]+|(?:sk-|ghp_|github_pat_)[a-zA-Z0-9_-]{10,}`)

// CleanToolOutput removes common credential values and terminal escape sequences.
func CleanToolOutput(body string) string { return clean(body, "\x00") }

func clean(body, dir string) string {
	body = strings.ToValidUTF8(body, "")
	body = strings.ReplaceAll(body, dir, ".")
	body = ansi.ReplaceAllString(body, "")
	body = sensitive.ReplaceAllString(body, "[скрыто]")
	return strings.TrimSpace(body)
}

type tail struct {
	mu   sync.Mutex
	data []byte
}

func (b *tail) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = append(b.data, p...)
	if len(b.data) > 8192 {
		b.data = b.data[len(b.data)-8192:]
	}
	return len(p), nil
}
func (b *tail) text() string { b.mu.Lock(); defer b.mu.Unlock(); return string(b.data) }
func environment() []string {
	var env []string
	for _, name := range []string{"PATH", "PATHEXT", "SYSTEMROOT", "WINDIR", "COMSPEC", "SYSTEMDRIVE", "TEMP", "TMP", "TMPDIR", "HOME", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "PROGRAMFILES", "PROGRAMFILES(X86)", "PROGRAMDATA", "LANG", "LC_ALL", "GOROOT", "GOCACHE", "GOPATH", "GOMODCACHE", "GOPROXY", "PLAYWRIGHT_BROWSERS_PATH"} {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	return append(env, "CI=1", "NO_COLOR=1", "GIT_TERMINAL_PROMPT=0", "npm_config_audit=false", "npm_config_fund=false", "npm_config_update_notifier=false", "npm_config_fetch_retries=1", "PIP_DISABLE_PIP_VERSION_CHECK=1", "PYTHONUTF8=1", "GOWORK=off")
}
func (r *runner) finish(step Step) bool {
	step.Output = clean(step.Output, r.dir)
	r.result.Steps = append(r.result.Steps, step)
	r.notify(step)
	return step.Status == "passed"
}
func (r *runner) fail(name, message string, blocked bool) bool {
	r.result.Blocked = blocked
	return r.finish(Step{Name: name, Status: "failed", Code: -1, Output: message})
}
func (r *runner) command(label string, timeout time.Duration, program string, args ...string) bool {
	return r.execute(label, timeout, "", program, args...)
}

// A CLI must exit successfully. A long-running HTTP application can instead
// signal readiness on the temporary loopback port supplied to its process.
func (r *runner) launch(label string, program string, args ...string) bool {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return r.fail(label, err.Error(), true)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	l.Close()
	return r.execute(label, time.Minute, port, program, args...)
}

func probe(ctx context.Context, port string) string {
	client := http.Client{Timeout: 700 * time.Millisecond, Transport: &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, path := range []string{"/health", "/"} {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+port+path, nil)
		res, err := client.Do(req)
		if err != nil {
			return ""
		}
		res.Body.Close()
		if res.StatusCode >= 200 && res.StatusCode < 300 {
			return path + " · " + res.Status
		}
	}
	return ""
}

func (r *runner) execute(label string, timeout time.Duration, port, program string, args ...string) bool {
	if r.ctx.Err() != nil {
		return false
	}
	start := time.Now()
	step := Step{Name: label, Status: "running", Code: -1}
	r.notify(step)
	ctx, cancel := context.WithTimeout(r.ctx, timeout)
	defer cancel()
	var out tail
	cmd := exec.Command(program, args...)
	cmd.Dir = r.dir
	cmd.Env = environment()
	if strings.HasSuffix(strings.ToLower(program), "node.exe") {
		cmd.Env = append(cmd.Env, "PATH="+filepath.Dir(program)+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	if port != "" {
		cmd.Env = append(cmd.Env, "HOST=127.0.0.1", "PORT="+port)
	}
	cmd.Stdout = &out
	cmd.Stderr = &out
	cmd.WaitDelay = 2 * time.Second
	stop, err := startTree(cmd)
	if err != nil {
		return r.fail(label, fmt.Sprintf("Не удалось запустить %s. %v", program, err), true)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var ready string
wait:
	for {
		select {
		case <-ctx.Done():
			stop()
			<-done
			err = ctx.Err()
			break wait
		case err = <-done:
			stop()
			break wait
		case <-tick.C:
			step.Output = clean(out.text(), r.dir)
			step.DurationMS = time.Since(start).Milliseconds()
			r.notify(step)
			if port != "" {
				if ready = probe(ctx, port); ready != "" {
					stop()
					<-done
					err = ctx.Err()
					break wait
				}
			}
		}
	}
	step.Output = out.text()
	step.DurationMS = time.Since(start).Milliseconds()
	step.Status = "passed"
	if cmd.ProcessState != nil {
		step.Code = cmd.ProcessState.ExitCode()
	}
	if ready != "" && err == nil {
		step.Code = 0
		step.Output += "\nHTTP GET " + ready + ". Проверочный сервер остановлен."
	}
	if err != nil {
		step.Status = "failed"
		if errors.Is(err, context.DeadlineExceeded) {
			step.Output += "\nПревышено время команды " + timeout.String()
			if port != "" {
				step.Output += ". Для HTTP-сервера используй HOST и PORT из окружения и возвращай статус 2xx на /health или /."
			}
		} else {
			step.Output += "\n" + err.Error()
		}
	}
	return r.finish(step)
}
