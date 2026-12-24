package devloop

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNoTests(t *testing.T) {
	var r runner
	for _, s := range []string{"0 passing (200ms)", "Ran 0 tests in 0s", "# tests 0", "no tests found"} {
		if !r.noTests(s) {
			t.Error("empty suite", s)
		}
	}
	for _, s := range []string{"10 passing (3ms)", "Ran 20 tests in 5s", "# tests 10"} {
		if r.noTests(s) {
			t.Error(s)
		}
	}
}
func TestLogClean(t *testing.T) {
	if got := clean("Authorization: Bearer abc123\nsecret=abcd\n/tmp/example/test.js", "/tmp/example"); strings.Contains(got, "abc") || strings.Contains(got, "/tmp") {
		t.Fatal(got)
	}
}

func TestStopProcess(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	result := runner{ctx: ctx, dir: t.TempDir(), notify: func(Step) {}}
	start := time.Now()
	if result.command("hang", time.Minute, "node", "-e", "setInterval(()=>{},1000)") || time.Since(start) > 5*time.Second || ctx.Err() == nil {
		t.Fatal(result.result)
	}
}
func TestServerLaunch(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	r := runner{ctx: ctx, dir: t.TempDir(), notify: func(Step) {}}
	if !r.launch("demo", "node", "-e", `require("http").createServer((req,res)=>{res.statusCode=req.url==="/health"?200:404;res.end()}).listen(+process.env.PORT,process.env.HOST)`) || !strings.Contains(r.last(), "/health · 200") {
		t.Fatal(r.result)
	}
}
func TestLocalPrograms(t *testing.T) {
	if os.Getenv("AGENTUM_TEST_PROGRAMS") == "" {
		t.Skip("opt in to testing local Go and Python installations")
	}
	for kind, files := range map[string]map[string]string{
		"python": {"main.py": "print('hello')", "test_example.py": "import unittest\nclass Test(unittest.TestCase):\n def test_value(self): self.assertEqual(4,2+2)"},
		"go":     {"go.mod": "module example.org/demo\n\ngo 1.24\n", "main.go": "package main\nfunc main(){println(\"hello\")}", "main_test.go": "package main\nimport \"testing\"\nfunc TestAdd(t *testing.T){if 2+2!=4{t.Fatal()}}"},
	} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			for file, body := range files {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			result := Run(t.Context(), dir, nil)
			if !result.Passed || !strings.Contains(result.Steps[len(result.Steps)-1].Output, "hello") {
				t.Fatal(result)
			}
		})
	}
}
