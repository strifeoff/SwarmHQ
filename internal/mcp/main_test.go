package mcp

import (
	"os"
	"testing"
)

// TestMain doubles as the entry point of the fake server: when the test binary
// is started with the marker variable set, it serves MCP over the standard
// streams instead of running the tests. That is how the tests get a real
// subprocess without building a separate program.
func TestMain(m *testing.M) {
	if os.Getenv(envMarker) == "1" {
		fakeMain()
		return
	}
	os.Exit(m.Run())
}

// TestFakeMCPServer is the placeholder the fake subprocess is started with; the
// binary never reaches it, because fakeMain returns before the tests run.
func TestFakeMCPServer(t *testing.T) {
	t.Skip("эта команда запускает бинарник теста как MCP-сервер")
}
