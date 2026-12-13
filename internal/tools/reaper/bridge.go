package reaper

// This file holds the ReaScript bridge the pack writes next to the generated
// project scripts, and the process and network runners of the pack.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"strings"
	"time"
)

// bridgeScript is the Python bridge REAPER runs through. It is written by the
// pack on every operation, so a user can always read exactly what ran. The
// bridge takes the REAPER binary and the generated project script, starts
// REAPER with the script, and reports what happened.
const bridgeScript = `#!/usr/bin/env python3
"""Agentum REAPER bridge: run a generated project script inside REAPER.

Usage: agentum_bridge.py --reaper <path> --script <path>

The bridge starts REAPER headless with the generated script as a command-line
script. REAPER's own output is the result; this bridge only reports whether
the run succeeded.
"""
import argparse
import subprocess
import sys


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--reaper", required=True)
    parser.add_argument("--script", required=True)
    args = parser.parse_args()
    cmd = [args.reaper, "--new", "--nosplash", "-runscript", args.script]
    try:
        proc = subprocess.run(cmd, capture_output=True, text=True, timeout=1800)
    except FileNotFoundError:
        print(f"REAPER не найден: {args.reaper}", file=sys.stderr)
        return 2
    except subprocess.TimeoutExpired:
        print("REAPER не завершился за отведённое время", file=sys.stderr)
        return 3
    out = (proc.stdout or "").strip()
    err = (proc.stderr or "").strip()
    if out:
        print(out)
    if proc.returncode != 0:
        print(err or f"REAPER вернул код {proc.returncode}", file=sys.stderr)
        return proc.returncode
    return 0


if __name__ == "__main__":
    sys.exit(main())
`

// processRunner starts real processes; its output is the command's combined
// output and its life is bounded by the timeout the caller passes.
type processRunner struct{}

func (processRunner) Run(ctx context.Context, name string, args []string, timeout time.Duration) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, name, args...)
	out, err := cmd.CombinedOutput()
	if runCtx.Err() != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("команда не завершилась за %s и была остановлена", timeout)
		}
		return "", runCtx.Err()
	}
	text := strings.TrimRight(string(out), "\n")
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return fmt.Sprintf("код выхода: %d\n%s", exit.ExitCode(), text), nil
		}
		return "", fmt.Errorf("не удалось запустить %s: %w", name, err)
	}
	if text == "" {
		return "(без вывода)", nil
	}
	return text, nil
}

// netSend sends one real UDP datagram.
type netSend struct{}

func (netSend) Send(addr string, data []byte) error {
	conn, err := net.Dial("udp", addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = conn.Write(data)
	return err
}

// shellQuote writes a string as one POSIX shell word: single quotes, with
// every single quote inside closed and re-opened.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
