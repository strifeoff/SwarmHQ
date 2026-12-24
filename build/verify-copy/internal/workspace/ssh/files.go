// This file implements the file half of the workspace: reading, writing,
// listing, and removing, all inside the remote project root.
package sshfs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"

	"agentum/internal/workspace"
)

// The workspace is a file workspace, reports its root, and runs commands on the
// host, so every tool of the agent works over SSH.
var (
	_ workspace.Workspace = (*Workspace)(nil)
	_ workspace.Rootier   = (*Workspace)(nil)
	_ workspace.Runner    = (*Workspace)(nil)
)

// none is the result of an operation that only reports failure.
type none struct{}

// ReadFile returns the contents of a file inside the root.
func (ws *Workspace) ReadFile(p string) ([]byte, error) {
	return call(ws, "read "+p, func(r *remote) ([]byte, error) {
		real, err := r.resolve(p)
		if err != nil {
			return nil, err
		}
		file, err := r.files.OpenFile(real, os.O_RDONLY)
		if err != nil {
			return nil, fmt.Errorf("workspace: read %s: %w", p, err)
		}
		defer file.Close()
		return io.ReadAll(file)
	})
}

// WriteFile creates or overwrites a file, creating parent directories as needed.
// A symlink is refused, like in the local workspace, so a write cannot be turned
// into a write outside the root.
func (ws *Workspace) WriteFile(p string, data []byte) error {
	_, err := call(ws, "write "+p, func(r *remote) (none, error) {
		real, err := r.resolve(p)
		if err != nil {
			return none{}, err
		}
		if real == r.root {
			return none{}, fmt.Errorf("workspace: %s is the workspace root", p)
		}
		if info, err := r.files.Lstat(real); err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return none{}, fmt.Errorf("workspace: %s is a symlink and cannot be written", p)
			}
			if info.IsDir() {
				return none{}, fmt.Errorf("workspace: %s is a directory", p)
			}
		}
		if parent := path.Dir(real); parent != "" && parent != "." {
			if err := r.files.MkdirAll(parent); err != nil {
				return none{}, fmt.Errorf("workspace: create parents of %s: %w", p, err)
			}
		}
		file, err := r.files.Create(real)
		if err != nil {
			return none{}, fmt.Errorf("workspace: write %s: %w", p, err)
		}
		if _, err := file.Write(data); err != nil {
			_ = file.Close()
			return none{}, fmt.Errorf("workspace: write %s: %w", p, err)
		}
		if err := file.Close(); err != nil {
			return none{}, fmt.Errorf("workspace: write %s: %w", p, err)
		}
		return none{}, nil
	})
	return err
}

// ListDir returns the direct children of a directory, sorted by name.
func (ws *Workspace) ListDir(p string) ([]workspace.Entry, error) {
	return call(ws, "list "+p, func(r *remote) ([]workspace.Entry, error) {
		real, err := r.resolve(p)
		if err != nil {
			return nil, err
		}
		items, err := r.files.ReadDir(real)
		if err != nil {
			return nil, fmt.Errorf("workspace: list %s: %w", p, err)
		}
		rel := trimRoot(real, r.root)
		entries := make([]workspace.Entry, 0, len(items))
		for _, item := range items {
			entries = append(entries, entry(rel, item.Name(), item))
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
		return entries, nil
	})
}

// Stat describes a file or directory inside the root.
func (ws *Workspace) Stat(p string) (workspace.Entry, error) {
	return call(ws, "stat "+p, func(r *remote) (workspace.Entry, error) {
		real, err := r.resolve(p)
		if err != nil {
			return workspace.Entry{}, err
		}
		info, err := r.files.Stat(real)
		if err != nil {
			return workspace.Entry{}, fmt.Errorf("workspace: stat %s: %w", p, err)
		}
		return describe(r.root, real, info), nil
	})
}

// Remove deletes a file, a symlink, or an empty directory inside the root. The
// workspace root itself cannot be removed.
func (ws *Workspace) Remove(p string) error {
	_, err := call(ws, "remove "+p, func(r *remote) (none, error) {
		real, err := r.resolve(p)
		if err != nil {
			return none{}, err
		}
		if real == r.root {
			return none{}, errors.New("workspace: the workspace root cannot be removed")
		}
		info, err := r.files.Lstat(real)
		if err != nil {
			return none{}, fmt.Errorf("workspace: remove %s: %w", p, err)
		}
		if info.IsDir() {
			err = r.files.RemoveDirectory(real)
		} else {
			err = r.files.Remove(real)
		}
		if err != nil {
			return none{}, fmt.Errorf("workspace: remove %s: %w", p, err)
		}
		return none{}, nil
	})
	return err
}
