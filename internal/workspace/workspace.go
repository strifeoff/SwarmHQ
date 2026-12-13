// Package workspace provides sandboxed file access rooted at one directory.
// Every path is resolved inside the root, so tools built on a Workspace
// cannot read or modify anything outside it.
package workspace

import (
	"context"
	"io"
	"time"
)

// Entry describes one file or directory inside a workspace. Path is
// slash-separated and relative to the workspace root; the root itself is
// described as ".".
type Entry struct {
	Path    string
	Name    string
	Dir     bool
	Size    int64
	ModTime time.Time
}

// Workspace is file access confined to one root directory. Implementations
// reject paths that leave the root, including paths that escape through ".."
// or symlinks. An empty path or "." refers to the root.
type Workspace interface {
	ReadFile(path string) ([]byte, error)
	WriteFile(path string, data []byte) error
	ListDir(path string) ([]Entry, error)
	Stat(path string) (Entry, error)
	Remove(path string) error
}

// Rootier is implemented by workspaces that can report their root directory.
// The run_command tool uses it to pick the command working directory.
type Rootier interface {
	Root() string
}

// Runner is implemented by workspaces that run commands themselves, on the host
// the workspace lives on. The run_command tool prefers it over Rootier, so a
// command executes where the files are and the confirmation the user gives is
// the same for a local and a remote workspace.
type Runner interface {
	// Run runs command in the workspace root and copies its combined output to
	// out. A non-zero exit code is a result, reported through the first return
	// value, not an error; an error means the command could not run at all.
	// The command stops as soon as ctx is done.
	Run(ctx context.Context, command string, out io.Writer) (int, error)
}
