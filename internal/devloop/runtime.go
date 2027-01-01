package devloop

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

type Environment struct {
	Node, Npm, Python, Go, Git string
	CanInstall                 bool
}

func runtimeHome() string {
	home, e := os.UserConfigDir()
	if e != nil || !filepath.IsAbs(home) {
		return ""
	}
	return filepath.Join(home, "Agentum", "runtimes")
}
func nodeAt(dir string) (string, string) {
	if !filepath.IsAbs(dir) || strings.HasPrefix(dir, "\\\\") || strings.ContainsAny(dir, ";\n\r") {
		return "", ""
	}
	node := filepath.Join(dir, "node.exe")
	cli := filepath.Join(dir, "node_modules", "npm", "bin", "npm-cli.js")
	for _, file := range []string{node, cli} {
		if st, e := os.Stat(file); e != nil || !st.Mode().IsRegular() {
			return "", ""
		}
	}
	return node, cli
}
func nodeRuntime() (string, string) {
	node, _ := exec.LookPath("node")
	if runtime.GOOS != "windows" {
		npm, _ := exec.LookPath("npm")
		return node, npm
	}
	home := runtimeHome()
	if home != "" {
		if b, e := os.ReadFile(filepath.Join(home, "location")); e == nil {
			if n, c := nodeAt(string(b)); n != "" {
				return n, c
			}
		}
	}
	for _, dir := range []string{filepath.Dir(node), filepath.Join(os.Getenv("ProgramFiles"), "nodejs"), filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "nodejs"), filepath.Join(home, "node")} {
		if n, c := nodeAt(dir); n != "" {
			return n, c
		}
	}
	return "", ""
}
func Inspect() Environment {
	var e Environment
	e.Node, e.Npm = nodeRuntime()
	e.CanInstall = runtime.GOOS == "windows" && runtime.GOARCH == "amd64" && runtimeHome() != ""
	e.Python, _ = exec.LookPath("python3")
	if e.Python == "" {
		e.Python, _ = exec.LookPath("python")
	}
	e.Go, _ = exec.LookPath("go")
	e.Git, _ = exec.LookPath("git")
	return e
}

var installLock sync.Mutex

func ConfigureNode(ctx context.Context, dir string, download bool) error {
	if !Inspect().CanInstall {
		return errors.New("Поддерживается Windows x64")
	}
	if !installLock.TryLock() {
		return errors.New("Установка уже идёт")
	}
	defer installLock.Unlock()
	home := runtimeHome()
	if e := os.MkdirAll(home, 0700); e != nil {
		return e
	}
	if download {
		dir = filepath.Join(home, "node")
		if n, _ := nodeAt(dir); n == "" {
			if err := installNode(ctx, home, dir); err != nil {
				return err
			}
		}
	}
	if n, _ := nodeAt(dir); n == "" {
		return errors.New("Укажите локальную папку с node.exe и npm")
	}
	return os.WriteFile(filepath.Join(home, "location"), []byte(dir), 0600)
}
func installNode(ctx context.Context, home, dir string) error {
	client := http.Client{Timeout: 4 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	fetch := func(file string, max int64) ([]byte, error) {
		req, e := http.NewRequestWithContext(ctx, "GET", "https://nodejs.org/dist/latest-v24.x/"+file, nil)
		if e != nil {
			return nil, e
		}
		resp, e := client.Do(req)
		if e != nil {
			return nil, e
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return nil, fmt.Errorf("nodejs.org HTTP %d", resp.StatusCode)
		}
		b, e := io.ReadAll(io.LimitReader(resp.Body, max+1))
		if int64(len(b)) > max {
			return nil, errors.New("архив слишком велик")
		}
		return b, e
	}
	sums, e := fetch("SHASUMS256.txt", 1<<20)
	if e != nil {
		return e
	}
	m := regexp.MustCompile(`(?m)^([a-f0-9]{64}) +((node-v24\.\d+\.\d+-win-x64)\.zip)\r?$`).FindStringSubmatch(string(sums))
	if m == nil {
		return errors.New("Не найдена контрольная сумма Node.js 24")
	}
	data, e := fetch(m[2], 100<<20)
	if e != nil {
		return e
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != m[1] {
		return errors.New("SHA-256 архива Node.js не совпадает")
	}
	tmp, e := os.MkdirTemp(home, "extract-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(tmp)
	if e = extractNode(data, m[3]+"/", tmp); e != nil {
		return e
	}
	if n, _ := nodeAt(tmp); n == "" {
		return errors.New("Неполный комплект Node.js")
	}
	return os.Rename(tmp, dir)
}
func extractNode(data []byte, prefix, tmp string) error {
	z, e := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if e != nil {
		return e
	}
	root, e := os.OpenRoot(tmp)
	if e != nil {
		return e
	}
	defer root.Close()
	remaining := int64(512 << 20)
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		p, ok := strings.CutPrefix(f.Name, prefix)
		if !ok || !fs.ValidPath(p) || !filepath.IsLocal(p) || strings.ContainsAny(p, "\\:") || !f.Mode().IsRegular() || f.UncompressedSize64 > uint64(remaining) {
			return errors.New("Некорректная запись ZIP")
		}
		if e = root.MkdirAll(filepath.Dir(p), 0700); e != nil {
			return e
		}
		r, e := f.Open()
		if e != nil {
			return e
		}
		w, e := root.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0700)
		if e != nil {
			r.Close()
			return e
		}
		n, e := io.Copy(w, io.LimitReader(r, remaining+1))
		e = errors.Join(e, r.Close(), w.Close())
		if e != nil {
			return e
		}
		remaining -= n
		if remaining < 0 {
			return errors.New("Превышен размер ZIP")
		}
	}
	return nil
}
