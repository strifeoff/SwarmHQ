package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// These tests drive the /mcp command of the command line against a real MCP server
// started as a subprocess, so the wiring from the settings file to the printed
// list is checked end to end.

// fakeMCPServer is the miniature server the tests start. Writing it here keeps the
// tests independent of anything installed on the machine.
const fakeMCPServer = `package main

import (
	"context"
	"fmt"
	"os"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func main() {
	srv := server.NewMCPServer("fake", "1.0.0", server.WithToolCapabilities(false))
	tool := mcp.NewTool("read_note",
		mcp.WithDescription("Прочитать заметку"),
		mcp.WithString("name", mcp.Required()),
	)
	srv.AddTool(tool, func(_ context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		name, err := request.RequireString("name")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText("заметка: " + name), nil
	})
	if err := server.ServeStdio(srv); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
`

// buildFakeServer compiles the miniature server and returns the command that runs
// it. A compiled program is used because a server is started as a process, and a
// script would depend on an interpreter being present.
func buildFakeServer(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	source := filepath.Join(dir, "main.go")
	if err := os.WriteFile(source, []byte(fakeMCPServer), 0600); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "fake-mcp-server")
	if runtime.GOOS == "windows" {
		program += ".exe"
	}
	build := exec.Command("go", "build", "-o", program, source)
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Skipf("сборка фейкового сервера невозможна: %v\n%s", err, output)
	}
	return program
}

// mcpSettings writes a settings file with one MCP server in it.
func mcpSettings(t *testing.T, endpoint, program string) string {
	t.Helper()
	body := fmt.Sprintf(`{"endpoint":%q,"model":"","mcpServers":{"заметки":{"command":%q,"args":[]}}}`,
		endpoint, program)
	return rawSettingsFile(t, body)
}

// TestMCPCommandListsServer checks that /mcp prints the configured server with the
// tool it offers.
func TestMCPCommandListsServer(t *testing.T) {
	program := buildFakeServer(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[{"id":"demo"}]}`)
	}))
	t.Cleanup(server.Close)

	var output bytes.Buffer
	err := run(mcpSettings(t, server.URL, program), strings.NewReader("/mcp\n/quit\n"), &output, options{})
	if err != nil {
		t.Fatal(err)
	}
	text := output.String()
	for _, want := range []string{"заметки", "запущен", "mcp_zametki_read_note"} {
		if !strings.Contains(text, want) {
			t.Errorf("в выводе нет %q:\n%s", want, text)
		}
	}
}

// TestMCPCommandWithoutServers checks the default: without the section the command
// only says that nothing is configured.
func TestMCPCommandWithoutServers(t *testing.T) {
	var output bytes.Buffer
	err := run(settingsFile(t, "http://127.0.0.1:1/v1"), strings.NewReader("/mcp\n/quit\n"), &output, options{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "не настроены") {
		t.Fatalf("вывод = %q", output.String())
	}
}

// TestMCPCommandReportsBrokenServer checks that a server which cannot be started is
// explained in words, and that the session still works afterwards.
func TestMCPCommandReportsBrokenServer(t *testing.T) {
	var output bytes.Buffer
	path := rawSettingsFile(t, `{"endpoint":"http://127.0.0.1:1/v1","model":"",
	  "mcpServers":{"сломанный":{"command":"agentum-нет-такой-программы"}}}`)
	if err := run(path, strings.NewReader("/mcp\n/quit\n"), &output, options{}); err != nil {
		t.Fatal(err)
	}
	text := output.String()
	if !strings.Contains(text, "сломанный") {
		t.Fatalf("в выводе нет имени сервера:\n%s", text)
	}
	if !strings.Contains(text, "упал") {
		t.Fatalf("в выводе нет состояния отказа:\n%s", text)
	}
}

// TestMCPSettingsAreValidated checks that a broken section is reported as a
// settings error before anything is started.
func TestMCPSettingsAreValidated(t *testing.T) {
	path := rawSettingsFile(t, `{"endpoint":"http://127.0.0.1:1/v1","mcpServers":{"x":{"args":[]}}}`)
	var output bytes.Buffer
	err := run(path, strings.NewReader("/quit\n"), &output, options{})
	if err == nil || !strings.Contains(err.Error(), "настройки:") {
		t.Fatalf("run() = %v, want ошибку настроек", err)
	}
}
