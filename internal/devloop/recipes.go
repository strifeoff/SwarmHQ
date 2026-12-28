package devloop

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Run chooses a fixed recipe by project files. There is deliberately no
// model-supplied shell command or model-selected working directory here.
func Run(ctx context.Context, dir string, notify func(Step)) Result {
	if notify == nil {
		notify = func(Step) {}
	}
	r := runner{ctx: ctx, dir: dir, notify: notify}
	var passed bool
	switch {
	case r.exists("package.json"):
		passed = r.node()
	case r.exists("go.mod"):
		passed = r.golang()
	case r.exists("main.py") || r.exists("app.py") || r.exists("requirements.txt"):
		passed = r.python()
	case r.exists("index.html"):
		passed = r.browser(".")
	default:
		r.fail("Выбор способа запуска", "Нет точки входа. Для веб-приложения добавь index.html или package.json, для Go — go.mod, для Python — main.py.", false)
	}
	r.result.Passed = passed && ctx.Err() == nil
	return r.result
}
func (r *runner) exists(path string) bool {
	f, err := os.Lstat(filepath.Join(r.dir, path))
	return err == nil && f.Mode().IsRegular()
}
func (r *runner) last() string { return r.result.Steps[len(r.result.Steps)-1].Output }

var zeroTests = regexp.MustCompile(`(?im)^\s*(?:#\s*)?(?:0 passing\b|tests?\s*:?\s*0(?:\s+total)?\s*$|ran 0 tests\b)`)

func (r *runner) noTests(output string) bool {
	out := strings.ToLower(output)
	for _, s := range []string{"no tests found", "no test files found", "no tests were collected", "no tests to run", "no tests ran", "missing script: \"test\""} {
		if strings.Contains(out, s) {
			return true
		}
	}
	return zeroTests.MatchString(output)
}
func (r *runner) npm(args ...string) bool {
	label := "npm " + strings.Join(args, " ")
	invoke := func(program string, argv ...string) bool {
		if args[0] == "start" {
			return r.launch(label, program, argv...)
		}
		return r.command(label, 6*time.Minute, program, argv...)
	}
	if runtime.GOOS == "windows" {
		node, err := exec.LookPath("node.exe")
		if err != nil {
			return r.fail(label, "Не найден Node.js в PATH.", true)
		}
		cli := filepath.Join(filepath.Dir(node), "node_modules", "npm", "bin", "npm-cli.js")
		if _, err = os.Stat(cli); err != nil {
			return r.fail(label, "Не найден npm рядом с Node.js.", true)
		}
		return invoke(node, append([]string{cli}, args...)...)
	}
	return invoke("npm", args...)
}

func (r *runner) node() bool {
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	body, err := os.ReadFile(filepath.Join(r.dir, "package.json"))
	if err != nil || json.Unmarshal(body, &pkg) != nil {
		return r.fail("package.json", "Невалидный package.json", false)
	}
	npm := r.npm
	install := "install"
	if r.exists("package-lock.json") {
		install = "ci"
	}
	if !npm(install, "--ignore-scripts", "--no-audit", "--no-fund") {
		return false
	}
	for _, name := range []string{"typecheck", "build"} {
		if pkg.Scripts[name] != "" && !npm("run", name) {
			return false
		}
	}
	tests := 0
	for _, name := range []string{"test", "test:unit", "test:e2e"} {
		script := pkg.Scripts[name]
		if script == "" {
			continue
		}
		if strings.Contains(strings.ToLower(script), "--passwithnotests") {
			return r.fail("Проверка "+name, "Убери --passWithNoTests и настрой обнаружение тестов. Отсутствие тестов не считается успехом.", false)
		}
		if name == "test:e2e" && strings.Contains(script, "playwright") && r.exists("node_modules/@playwright/test/cli.js") {
			if !r.command("Playwright · установка браузера", 8*time.Minute, "node", "node_modules/@playwright/test/cli.js", "install", "chromium") {
				return false
			}
		}
		if !npm("run", name) {
			return false
		}
		if r.noTests(r.last()) {
			return r.fail(name, "Тесты не найдены. Проверь конфигурацию и пути к тестам.", false)
		}
		tests++
	}
	if tests == 0 {
		return r.fail("Тесты", "Добавь в package.json скрипт test и реальные тесты функций проекта.", false)
	}
	for _, dir := range []string{"dist", "build", "out", "."} {
		if r.exists(filepath.Join(dir, "index.html")) {
			if dir == "." && pkg.Scripts["build"] != "" {
				return r.fail("Запуск", "Нет собранного index.html в dist, build или out.", false)
			}
			return r.browser(dir)
		}
	}
	if pkg.Scripts["start"] != "" {
		return npm("start")
	}
	if r.exists("index.js") {
		return r.launch("node index.js", "node", "index.js")
	}
	return r.fail("Запуск", "Нет index.html или запускаемого приложения. Добавь npm start для консольной программы.", false)
}
func (r *runner) golang() bool {
	if !r.command("go mod download", 5*time.Minute, "go", "mod", "download") || !r.command("go build ./...", 3*time.Minute, "go", "build", "./...") || !r.command("go test ./...", 3*time.Minute, "go", "test", "-count=1", "./...") {
		return false
	}
	if !strings.Contains(r.last(), "ok ") && !strings.Contains(r.last(), "ok\t") {
		return r.fail("go test", "Нет прошедших тестов. Добавь тесты *_test.go.", false)
	}
	return r.launch("go run .", "go", "run", ".")
}
func (r *runner) python() bool {
	py := "python"
	if runtime.GOOS != "windows" {
		py = "python3"
	}
	usePytest := false
	if r.exists("requirements.txt") {
		if !r.command("python -m venv .venv", 2*time.Minute, py, "-m", "venv", ".venv") {
			return false
		}
		py = filepath.Join(r.dir, ".venv", "bin", "python")
		if runtime.GOOS == "windows" {
			py = filepath.Join(r.dir, ".venv", "Scripts", "python.exe")
		}
		if !r.command("pip install -r requirements.txt", 6*time.Minute, py, "-m", "pip", "install", "--no-input", "-r", "requirements.txt") {
			return false
		}
		req, _ := os.ReadFile(filepath.Join(r.dir, "requirements.txt"))
		usePytest = strings.Contains(strings.ToLower(string(req)), "pytest")
	}
	if usePytest {
		if !r.command("python -m pytest", 3*time.Minute, py, "-m", "pytest", "-q") {
			return false
		}
	} else {
		tests := "."
		if st, e := os.Stat(filepath.Join(r.dir, "tests")); e == nil && st.IsDir() {
			tests = "tests"
		}
		if !r.command("python -m unittest discover", 3*time.Minute, py, "-m", "unittest", "discover", "-s", tests) {
			return false
		}
	}
	if r.noTests(r.last()) {
		return r.fail("Тесты", "Не найдено тестов Python.", false)
	}
	entry := "main.py"
	if !r.exists(entry) {
		entry = "app.py"
	}
	if !r.exists(entry) {
		return r.fail("Запуск", "Нет main.py или app.py", false)
	}
	return r.launch(fmt.Sprintf("python %s", entry), py, entry)
}
