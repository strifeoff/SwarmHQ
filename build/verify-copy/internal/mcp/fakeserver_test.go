package mcp

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// This file holds a miniature MCP server used by the tests. It is started as a
// real subprocess, exactly like a server a user configures, so the tests exercise
// the stdio transport, the supervision and the shutdown for real.
//
// The server program is this test binary itself, re-run with the marker
// environment variable set; see fakeServerCommand.

// envMarker is the variable that tells the test binary to act as a server
// instead of running the tests.
const envMarker = "AGENTUM_MCP_FAKE_SERVER"

// fakeMain runs the fake server over the standard streams. It is called from
// TestMain when the binary was started as a server.
func fakeMain() {
	mode := os.Getenv("AGENTUM_MCP_FAKE_MODE")
	srv := server.NewMCPServer("fake", "1.0.0", server.WithToolCapabilities(false))

	// echo answers with the arguments it was given, which lets a test check that
	// the arguments and the schema survive the trip.
	echo := mcp.NewTool("echo",
		mcp.WithDescription("Повторить текст"),
		mcp.WithString("text", mcp.Required(), mcp.Description("Текст")),
	)
	srv.AddTool(echo, func(_ context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		text, err := request.RequireString("text")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText("эхо: " + text), nil
	})

	// boom always answers with an error result, to check how an error is shown.
	boom := mcp.NewTool("boom", mcp.WithDescription("Всегда падает"))
	srv.AddTool(boom, func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultError("намеренная ошибка"), nil
	})

	// slow sleeps, so a call timeout can be observed.
	slow := mcp.NewTool("slow", mcp.WithDescription("Долго думает"))
	srv.AddTool(slow, func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		seconds, _ := strconv.Atoi(os.Getenv("AGENTUM_MCP_FAKE_SLOW"))
		if seconds <= 0 {
			seconds = 5
		}
		select {
		case <-time.After(time.Duration(seconds) * time.Second):
			return mcp.NewToolResultText("проспал"), nil
		case <-ctx.Done():
			return mcp.NewToolResultError("отменено"), nil
		}
	})

	// die kills the process, to check that a crash is noticed and handled.
	die := mcp.NewTool("die", mcp.WithDescription("Убить процесс"))
	srv.AddTool(die, func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		code := 1
		if raw := os.Getenv("AGENTUM_MCP_FAKE_EXIT"); raw != "" {
			if parsed, err := strconv.Atoi(raw); err == nil {
				code = parsed
			}
		}
		fmt.Fprintln(os.Stderr, "сервер падает намеренно")
		os.Exit(code)
		return nil, nil
	})

	// env reports the environment the server was started with.
	env := mcp.NewTool("env", mcp.WithDescription("Показать переменную окружения"))
	srv.AddTool(env, func(_ context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		name, err := request.RequireString("name")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		value, ok := os.LookupEnv(name)
		if !ok {
			return mcp.NewToolResultText("(не задана)"), nil
		}
		return mcp.NewToolResultText(value), nil
	})

	if mode == "crash-on-start" {
		// A server that dies before answering anything: the client must notice
		// that the handshake never completed.
		os.Exit(3)
	}

	if err := server.ServeStdio(srv); err != nil {
		fmt.Fprintln(os.Stderr, "ошибка сервера:", err)
		os.Exit(1)
	}
}

// fakeServerCommand returns the command that starts the fake server as a
// subprocess: the running test binary, told to serve instead of testing.
func fakeServerCommand() (string, []string, []string) {
	exe, err := os.Executable()
	if err != nil {
		exe = os.Args[0]
	}
	return exe, []string{"-test.run=TestFakeMCPServer"}, []string{envMarker + "=1"}
}

// serverOptions returns the options the tests use, with short timeouts so that a
// failing server is noticed quickly.
func serverOptions() Options {
	return Options{
		StartTimeout:   5 * time.Second,
		CallTimeout:    2 * time.Second,
		ShutdownWait:   2 * time.Second,
		RestartBackoff: 10 * time.Millisecond,
		MaxRestarts:    2,
	}
}

// waitFor polls condition until it holds or the deadline passes.
func waitFor(timeout time.Duration, condition func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return condition()
}

// containsString reports whether the list holds the value.
func containsString(list []string, value string) bool {
	for _, item := range list {
		if strings.TrimSpace(item) == value {
			return true
		}
	}
	return false
}
