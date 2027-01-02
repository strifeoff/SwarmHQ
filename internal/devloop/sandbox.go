package devloop

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

const nodeImage = "node:24-bookworm-slim"
const pythonImage = "python:3.13-slim"
const goImage = "golang:1.25-bookworm"

func dockerPlan(files map[string]string) (image, script string, err error) {
	const prelude = "set -eu\ncd /work\ntar -xf - --no-same-owner\n"
	switch {
	case files["package.json"] != "":
		var pkg struct{ Scripts map[string]string }
		if json.Unmarshal([]byte(files["package.json"]), &pkg) != nil {
			return "", "", errors.New("Некорректный package.json")
		}
		install := "install"
		if files["package-lock.json"] != "" {
			install = "ci"
		}
		script = prelude + "npm " + install + " --ignore-scripts --no-audit --no-fund\n"
		tests := 0
		for _, s := range []string{"typecheck", "build", "test", "test:unit", "test:e2e"} {
			if pkg.Scripts[s] == "" {
				continue
			}
			if strings.HasPrefix(s, "test") {
				tests++
				if strings.Contains(strings.ToLower(pkg.Scripts[s]), "--passwithnotests") {
					return "", "", errors.New("Уберите --passWithNoTests")
				}
			}
			script += "echo 'npm run " + s + "'\nnpm run " + s + "\n"
		}
		if tests == 0 {
			return "", "", errors.New("Добавьте тесты в package.json")
		}
		if pkg.Scripts["build"] != "" && files["index.html"] != "" {
			script += "test -s dist/index.html || test -s build/index.html || test -s out/index.html\n"
		}
		return nodeImage, script, nil
	case files["go.mod"] != "":
		return goImage, prelude + "go build ./...\ngo test -count=1 -v ./... > /tmp/test.log 2>&1 || { cat /tmp/test.log; exit 1; }\ncat /tmp/test.log\ngrep -q '^--- PASS:' /tmp/test.log", nil
	case files["main.py"] != "" || files["app.py"] != "" || files["requirements.txt"] != "":
		script = prelude
		if files["requirements.txt"] != "" {
			script += "python -m pip install --target /work/packages -r requirements.txt\nexport PYTHONPATH=/work/packages\n"
		}
		if strings.Contains(files["requirements.txt"], "pytest") {
			script += "python -m pytest -q"
		} else {
			script += "python -m unittest discover"
			for p := range files {
				if strings.HasPrefix(p, "tests/") {
					script += " -s tests"
					break
				}
			}
		}
		return pythonImage, script, nil
	default:
		return "", "", errors.New("В Docker поддержаны npm с тестами, Python и Go. Для статической страницы нужен локальный браузер или проект с тестами.")
	}
}
func dockerInput(files map[string]string) (*bytes.Buffer, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for p, s := range files {
		if !fs.ValidPath(p) || !filepath.IsLocal(p) || strings.ContainsAny(p, "\\:\x00") || len(p) > 200 || len(s) > 256<<10 || buf.Len() > 32<<20 {
			return nil, errors.New("Недопустимый файл контейнера")
		}
		if err := tw.WriteHeader(&tar.Header{Name: p, Mode: 0600, Size: int64(len(s)), Typeflag: tar.TypeReg}); err != nil {
			return nil, err
		}
		if _, err := tw.Write([]byte(s)); err != nil {
			return nil, err
		}
	}
	if e := tw.Close(); e != nil {
		return nil, e
	}
	return &buf, nil
}
func dockerArgs(id, image, script string, online bool) []string {
	network := "none"
	if online {
		network = "bridge"
	}
	return []string{"run", "--rm", "--pull=never", "--name", id, "--network=" + network, "--cap-drop=ALL", "--security-opt=no-new-privileges", "--read-only", "--pids-limit=192", "--cpus=2", "--memory=2g", "--memory-swap=2g", "--user=10001:10001", "--tmpfs=/work:rw,exec,nosuid,nodev,size=1g,mode=1777", "--tmpfs=/tmp:rw,exec,nosuid,nodev,size=512m,mode=1777", "-e", "HOME=/tmp", "-e", "CI=1", "-e", "GOPATH=/tmp/go", "-e", "GOCACHE=/tmp/cache", "-e", "GOTOOLCHAIN=local", "-e", "npm_config_fetch_retries=0", "-i", "--entrypoint=/bin/sh", image, "-c", script}
}

// Only a tar of the candidate is streamed to Docker. No host paths, sockets,
// model-supplied flags or implicit fallback to local execution.
func RunDocker(ctx context.Context, files map[string]string, online bool, notify func(Step)) Result {
	if notify == nil {
		notify = func(Step) {}
	}
	start := time.Now()
	step := Step{Name: "Docker · сборка и тесты", Code: -1, Status: "running"}
	finish := func(ok, blocked bool, log string) Result {
		step.Status = "failed"
		if ok {
			step.Status = "passed"
		}
		step.Output = clean(log, "\x00")
		step.DurationMS = time.Since(start).Milliseconds()
		notify(step)
		return Result{Passed: ok, Blocked: blocked, Steps: []Step{step}}
	}
	image, script, e := dockerPlan(files)
	if e != nil {
		return finish(false, files["package.json"] == "", e.Error())
	}
	step.Name += " · " + image
	input, e := dockerInput(files)
	if e != nil {
		return finish(false, true, e.Error())
	}
	executable, e := exec.LookPath("docker")
	if e != nil {
		return finish(false, true, "Docker не найден. Запустите Docker Desktop и проверьте PATH.")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	id := "agentum-" + uuid.NewString()
	cmd := exec.CommandContext(ctx, executable, dockerArgs(id, image, script, online)...)
	cmd.Stdin = input
	var out tail
	cmd.Stdout = &out
	cmd.Stderr = &out
	cmd.WaitDelay = 2 * time.Second
	notify(step)
	e = cmd.Run()
	if cmd.ProcessState != nil {
		step.Code = cmd.ProcessState.ExitCode()
	}
	if ctx.Err() != nil {
		cleanup, end := context.WithTimeout(context.Background(), 12*time.Second)
		defer end()
		_ = exec.CommandContext(cleanup, executable, "rm", "-f", id).Run()
		return finish(false, true, "Остановка Docker. "+ctx.Err().Error())
	}
	log := out.text()
	if step.Code < 0 || step.Code == 125 || step.Code == 126 || step.Code == 127 {
		return finish(false, true, fmt.Sprintf("Проверьте запуск Docker и наличие образа. Для установки выполните docker pull %s\n%s", image, log))
	}
	if e != nil {
		network := !online && (strings.Contains(log, "ENOTFOUND") || strings.Contains(log, "EAI_AGAIN") || strings.Contains(log, "Network is unreachable") || strings.Contains(log, "network is unreachable") || strings.Contains(log, "Temporary failure in name resolution"))
		if network {
			log = "Для зависимостей требуется сеть контейнера.\n" + log
		}
		return finish(false, network, log)
	}
	if (&runner{}).noTests(log) {
		return finish(false, false, log+"\nТесты не найдены.")
	}
	return finish(true, false, log+"\nПроверены команды контейнера. Запуск в браузере не выполнялся.")
}
