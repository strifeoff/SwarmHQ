//go:build windows

package mcp

import "os/exec"

// prepare does nothing on Windows: the client stops the server process itself,
// and a job object here would need platform code the portable build has no use
// for.
func prepare(*exec.Cmd) {}
