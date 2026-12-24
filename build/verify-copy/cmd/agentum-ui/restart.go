package main

// This file holds the contour restart: the button in the interface asks for
// another contour, and the process replaces itself with a run there. When the
// target is not the stable contour and the repository with a Go toolchain is
// at hand, the restart goes through scripts/dev.sh, which rebuilds the
// freshest code first — that is how the changes of a self-development run are
// seen working. Otherwise the same binary is re-executed with the new
// contour. The session token travels in the environment, so the open page
// keeps its token and reconnects to the new process.

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"agentum/internal/state"
)

// restartContour replaces this process with a run of the given contour,
// keeping the command line and the session token. baseArgs is the command
// line the run started with, already carrying the address to keep. It never
// returns on success; a failed restart is reported and ends the process.
func restartContour(token, contour string, baseArgs []string) {
	args := contourArgs(baseArgs, contour)
	env := os.Environ()
	if token != "" {
		env = append(env, "AGENTUM_TOKEN="+token)
	}
	name, argv := contourCommand(args, contour)
	if err := restartProcess(name, argv, env); err != nil {
		fmt.Fprintln(os.Stderr, "перезапуск не удался:", err)
		os.Exit(1)
	}
	os.Exit(0) // reached where exec only spawns: the child already runs
}

// withAddr returns the command line with -addr replaced by addr, in both flag
// forms, or with -addr appended when the run had none. The restarted process
// binds the same port, so the page open in the browser reconnects on its own.
func withAddr(args []string, addr string) []string {
	out := make([]string, 0, len(args)+2)
	have := false
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-addr":
			out = append(out, args[i], addr)
			have = true
			i++ // the old value, if any, is skipped
		case strings.HasPrefix(args[i], "-addr="):
			out = append(out, "-addr="+addr)
			have = true
		default:
			out = append(out, args[i])
		}
	}
	if !have {
		out = append(out, "-addr", addr)
	}
	return out
}

// listenRetry binds the address, retrying for a few seconds while it is still
// in use: on the platforms without in-place exec the old process may not have
// released the port by the time the new one binds.
func listenRetry(addr string) (net.Listener, error) {
	var listener net.Listener
	var err error
	for attempt := 0; attempt < 25; attempt++ {
		listener, err = net.Listen("tcp", addr)
		if err == nil {
			return listener, nil
		}
		if !errors.Is(err, syscall.EADDRINUSE) {
			return nil, err
		}
		time.Sleep(200 * time.Millisecond)
	}
	return nil, err
}

// contourCommand picks the program of the restart: the dev script rebuilds
// the freshest code when the target is not the stable contour and the
// repository with a toolchain is at hand; otherwise the same binary runs.
// The dev script goes through the absolute /bin/sh path: syscall.Exec does
// not search PATH the way execvp does.
func contourCommand(args []string, contour string) (string, []string) {
	if contour != state.ContourStable && canRebuild(".") {
		return "/bin/sh", append([]string{"/bin/sh", "scripts/dev.sh", "--ui"}, args...)
	}
	exe, err := os.Executable()
	if err != nil || exe == "" {
		exe = os.Args[0]
	}
	return exe, append([]string{exe}, args...)
}

// contourArgs returns the command line of the run with the contour replaced:
// the -contour flag is rewritten in both its forms, a dangling one gets the
// new value, and the flag is appended when the run had none.
func contourArgs(args []string, contour string) []string {
	out := make([]string, 0, len(args)+2)
	have := false
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-contour":
			out = append(out, args[i], contour)
			have = true
			i++ // the old value, if any, is skipped
		case strings.HasPrefix(args[i], "-contour="):
			out = append(out, "-contour="+contour)
			have = true
		default:
			out = append(out, args[i])
		}
	}
	if !have {
		out = append(out, "-contour", contour)
	}
	return out
}

// canRebuild reports whether the dev script and a Go toolchain are at hand
// under root, so the restart can rebuild the freshest code first.
func canRebuild(root string) bool {
	if _, err := os.Stat(filepath.Join(root, "scripts", "dev.sh")); err != nil {
		return false
	}
	if os.Getenv("GO") != "" {
		return true
	}
	if _, err := exec.LookPath("go"); err == nil {
		return true
	}
	info, err := os.Stat(filepath.Join(root, ".toolchain", "go", "bin", "go"))
	return err == nil && !info.IsDir()
}
