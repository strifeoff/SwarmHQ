// This file answers /connect: what the connection looks like and whether the
// workspace really works.
package sshfs

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Report is the outcome of one connection check, for the diagnostics of the
// command line. Every field is a short technical string; the interface prints the
// labels.
type Report struct {
	// Target is user@host:port.
	Target string
	// Server is the software version the host announced.
	Server string
	// Home is the home directory of the account.
	Home string
	// Root is the canonical remote project root every path stays inside.
	Root string
	// Identities are the keys offered to the host.
	Identities []string
	// HostKeys says where the host keys are checked.
	HostKeys string
	// Password says whether the interactive password was needed.
	Password bool
	// Commands is the outcome of the command probe.
	Commands string
	// Sandbox is the outcome of the file round trip inside the root.
	Sandbox string
	// Elapsed is how long the connection took to establish.
	Elapsed time.Duration
}

// Diagnostics checks the workspace: it runs one command on the host and one file
// round trip inside the root, which are exactly the two things the agent tools
// depend on. A failing probe is reported in the report, not as an error, so the
// user sees everything at once.
func (ws *Workspace) Diagnostics(ctx context.Context) Report {
	ws.mu.Lock()
	// The root is read here rather than through Root(), which takes the same
	// lock.
	root := ""
	if ws.live != nil {
		root = ws.live.root
	}
	report := Report{
		Target:     ws.target.String(),
		Server:     ws.seen.server,
		Home:       ws.seen.home,
		Root:       root,
		HostKeys:   ws.hostKeys,
		Password:   ws.seen.password,
		Elapsed:    ws.seen.spend,
		Identities: make([]string, 0, len(ws.seen.ids)),
	}
	for _, id := range ws.seen.ids {
		report.Identities = append(report.Identities, id.String())
	}
	ws.mu.Unlock()

	var out strings.Builder
	code, err := ws.Run(ctx, "printf agentum", &out)
	switch {
	case err != nil:
		report.Commands = fmt.Sprintf("error: %v", err)
	case code != 0:
		report.Commands = fmt.Sprintf("exit %d: %s", code, strings.TrimSpace(out.String()))
	case strings.TrimSpace(out.String()) != "agentum":
		report.Commands = fmt.Sprintf("unexpected output %q", strings.TrimSpace(out.String()))
	default:
		report.Commands = "ok"
	}
	report.Sandbox = ws.sandboxProbe()
	return report
}

// sandboxProbe writes, reads, and removes one file inside the root and reports
// whether the round trip worked.
func (ws *Workspace) sandboxProbe() string {
	name := fmt.Sprintf(".agentum-check-%d", time.Now().UnixNano())
	body := "agentum"
	if err := ws.WriteFile(name, []byte(body)); err != nil {
		return fmt.Sprintf("error: %v", err)
	}
	data, err := ws.ReadFile(name)
	if err == nil && string(data) != body {
		err = fmt.Errorf("read back %q instead of %q", string(data), body)
	}
	if err != nil {
		_ = ws.Remove(name)
		return fmt.Sprintf("error: %v", err)
	}
	if err := ws.Remove(name); err != nil {
		return fmt.Sprintf("the file was read back, but %s is still there: %v", name, err)
	}
	return "ok"
}
