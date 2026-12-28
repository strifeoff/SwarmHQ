package devloop

import (
	"context"
	"runtime"
	"strings"
	"time"
)

// These are labels for fixed argument vectors, never shell input.
func CheckCommands() []string {
	return []string{"npm install", "npm run typecheck", "npm run build", "npm run test", "npm start", "node --test", "node index.js", "go test ./...", "go build ./...", "go run .", "python -m unittest discover", "python -m pytest", "python main.py", "verify"}
}

// Check runs an optional worker probe in a client-created directory. It does
// not replace the mandatory independent verification of the merged project.
func Check(ctx context.Context, dir, command string) Result {
	if command == "verify" {
		return Run(ctx, dir, nil)
	}
	r := runner{ctx: ctx, dir: dir, notify: func(Step) {}}
	py := "python"
	if runtime.GOOS != "windows" {
		py = "python3"
	}
	const timeout = 3 * time.Minute
	if strings.HasPrefix(command, "npm ") && !r.exists("package.json") || strings.HasPrefix(command, "go ") && !r.exists("go.mod") {
		r.fail(command, "В рабочей копии отсутствует package.json или go.mod", true)
		return r.result
	}
	var ok bool
	switch command {
	case "npm install":
		ok = r.npm("install", "--ignore-scripts", "--no-audit", "--no-fund")
	case "npm run typecheck", "npm run build", "npm run test", "npm start":
		ok = r.npm(strings.Fields(command)[1:]...)
	case "node --test":
		ok = r.command(command, timeout, "node", "--test")
	case "node index.js":
		ok = r.launch(command, "node", "index.js")
	case "go test ./...":
		ok = r.command(command, timeout, "go", "test", "-count=1", "./...")
	case "go build ./...":
		ok = r.command(command, timeout, "go", "build", "./...")
	case "go run .":
		ok = r.launch(command, "go", "run", ".")
	case "python -m unittest discover":
		ok = r.command(command, timeout, py, "-m", "unittest", "discover")
	case "python -m pytest":
		ok = r.command(command, timeout, py, "-m", "pytest", "-q")
	case "python main.py":
		ok = r.launch(command, py, "main.py")
	default:
		r.fail("run_command", "Команда отсутствует в списке разрешённых проверок", true)
	}
	r.result.Passed = ok && ctx.Err() == nil
	return r.result
}
