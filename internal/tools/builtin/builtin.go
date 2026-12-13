// Package builtin provides the workspace tools the agent can call: file
// reading and writing, directory listing, text search, and shell commands.
// All file tools operate inside a workspace.Workspace and never panic; every
// failure is returned as a human-readable error for the model.
package builtin

import (
	"context"
	"encoding/json"
	"fmt"

	"agentum/internal/agentlog"
	"agentum/internal/core"
	"agentum/internal/diff"
	"agentum/internal/workspace"
)

// Approve confirms a shell command before run_command executes it. In the
// CLI it asks the user; in tests it can accept or refuse directly.
type Approve func(command string) (bool, error)

// Option configures the built tools beyond the workspace and the approval.
type Option func(*toolOptions)

// toolOptions are the settings the built tools share.
type toolOptions struct {
	journal *agentlog.Journal
	slot    string
}

// WithJournal records the diffs of write_file and edit_file in the journal
// under the given slot label, so the interface can show what the agent
// changed. A nil journal keeps the tools silent.
func WithJournal(j *agentlog.Journal, slot string) Option {
	return func(o *toolOptions) { o.journal = j; o.slot = slot }
}

// NewTools returns the built-in workspace tools in registration order.
// A nil approve disables run_command, which then reports that confirmation
// is unavailable instead of running anything.
func NewTools(ws workspace.Workspace, approve Approve, opts ...Option) []core.Tool {
	settings := toolOptions{}
	for _, opt := range opts {
		opt(&settings)
	}
	tools := []core.Tool{
		NewReadFile(ws, DefaultReadMaxBytes),
		NewWriteFile(ws, DefaultWriteMaxBytes, settings.journal, settings.slot),
		NewEditFile(ws, DefaultWriteMaxBytes, settings.journal, settings.slot),
		NewListDir(ws, DefaultListMaxEntries),
		NewSearch(ws, DefaultSearchMaxResults),
		NewFindFile(ws, DefaultFindMaxResults),
		NewRunCommand(ws, approve, DefaultRunTimeout),
		NewGit(ws, approve),
	}
	return append(tools, NewBackgroundTools(ws, approve)...)
}

// recordDiff journals the unified diff of one file change, when a journal
// was configured. A diff too large for the journal is clipped; a failure to
// read the old content simply skips the record — the change itself already
// happened.
func recordDiff(j *agentlog.Journal, slot, path string, oldText, newText []byte) {
	if j == nil {
		return
	}
	const maxDiffBytes = 8 << 10
	const maxDiffFileBytes = 4 << 20
	if int64(len(oldText)) > maxDiffFileBytes || int64(len(newText)) > maxDiffFileBytes {
		return
	}
	text := diff.Unified(string(oldText), string(newText), diff.DefaultContext)
	if text == "" {
		return
	}
	if len(text) > maxDiffBytes {
		text = text[:maxDiffBytes] + "\n… дифф обрезан\n"
	}
	j.Record(slot, agentlog.KindFileDiff, map[string]string{"path": path, "diff": text})
}

// oldContent reads the file before it is overwritten, for the diff record;
// a missing or unreadable file yields empty bytes, which the diff renders
// as a plain creation.
func oldContent(ws workspace.Workspace, path string) []byte {
	data, err := ws.ReadFile(path)
	if err != nil {
		return nil
	}
	return data
}

// decode unmarshals tool arguments into v, reporting a readable error.
func decode(v any, args json.RawMessage) error {
	if err := json.Unmarshal(args, v); err != nil {
		return fmt.Errorf("не разобраны аргументы: %w", err)
	}
	return nil
}

// ctxDone reports whether the caller cancelled the request, so tools can
// stop early instead of doing more work nobody waits for.
func ctxDone(ctx context.Context) bool {
	return ctx.Err() != nil
}
