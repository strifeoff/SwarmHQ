// This file keeps every path inside the remote project root. The rules are the
// ones the local workspace follows: a path may contain ".." and symlinks, but
// anything that resolves outside the root is rejected.
package sshfs

import (
	"errors"
	"fmt"
	"os"
	"path"
	"strings"

	"agentum/internal/workspace"
)

// resolve maps a workspace path to a remote path inside the root. An empty path
// or "." is the root itself. Symlinks are followed, but the resolved path must
// still be the root or lie below it.
func (r *remote) resolve(p string) (string, error) {
	rel, err := relPath(p, r.root)
	if err != nil {
		return "", err
	}
	if rel == "." {
		return r.root, nil
	}
	real, err := canonical(r.files, path.Join(r.root, rel))
	if err != nil {
		return "", err
	}
	if !insideRoot(r.root, real) {
		return "", escapeErr(p)
	}
	return real, nil
}

// relPath maps a workspace path to a cleaned slash-separated path below the
// root: "." for the root itself. An absolute path is accepted only when it lies
// inside the root; anything that climbs above the root is rejected.
func relPath(p, root string) (string, error) {
	if strings.ContainsRune(p, 0) {
		return "", errors.New("workspace: path contains NUL")
	}
	cleaned := path.Clean(strings.TrimSpace(p))
	if cleaned == "" || cleaned == "." {
		return ".", nil
	}
	if path.IsAbs(cleaned) {
		rel := trimRoot(cleaned, root)
		if rel == "" {
			return "", escapeErr(p)
		}
		if rel == "." {
			return ".", nil
		}
		cleaned = rel
	}
	if !contained(cleaned) {
		return "", escapeErr(p)
	}
	return cleaned, nil
}

// trimRoot strips the root prefix from an absolute path. It returns "." for the
// root itself and "" when the path is not below the root.
func trimRoot(abs, root string) string {
	abs = path.Clean(abs)
	root = path.Clean(root)
	if root != "/" {
		root = strings.TrimSuffix(root, "/")
	}
	if abs == root {
		return "."
	}
	if !strings.HasPrefix(abs, root+"/") {
		return ""
	}
	return strings.TrimPrefix(abs, root+"/")
}

// contained reports whether a cleaned path stays inside the root: no ".."
// segment and no absolute path.
func contained(p string) bool {
	if p == "" || p == "." || p == ".." || path.IsAbs(p) {
		return false
	}
	for _, segment := range strings.Split(p, "/") {
		if segment == ".." {
			return false
		}
	}
	return true
}

// insideRoot reports whether a resolved remote path is the root or below it.
func insideRoot(root, real string) bool {
	return trimRoot(path.Clean(real), root) != ""
}

// canonical resolves the symlinks of an existing remote path. When the tail of
// the path does not exist yet, the deepest existing ancestor is resolved and the
// missing components are appended literally, so a write can create a new file
// without ever following an unresolved link component.
func canonical(files filesAPI, p string) (string, error) {
	real, err := files.RealPath(p)
	if err == nil && real != "" {
		return path.Clean(real), nil
	}
	if broken(err) {
		// The connection is gone, so there is nothing left to resolve.
		return "", err
	}
	parent := path.Dir(p)
	if parent == p {
		if err != nil {
			return "", fmt.Errorf("workspace: cannot resolve %s: %w", p, err)
		}
		return "", fmt.Errorf("workspace: cannot resolve %s", p)
	}
	resolved, err := canonical(files, parent)
	if err != nil {
		return "", err
	}
	return path.Join(resolved, path.Base(p)), nil
}

// escapeErr reports a path that leaves the workspace root.
func escapeErr(p string) error {
	return fmt.Errorf("workspace: %q escapes the workspace root", p)
}

// entry builds a workspace entry for a child of the directory rel, where rel is
// the slash-separated path of that directory inside the root.
func entry(rel, name string, info os.FileInfo) workspace.Entry {
	return workspace.Entry{
		Path:    path.Join(rel, name),
		Name:    name,
		Dir:     info.IsDir(),
		Size:    info.Size(),
		ModTime: info.ModTime(),
	}
}

// describe builds the entry of a path itself, used by Stat. The root is
// described as ".".
func describe(root, real string, info os.FileInfo) workspace.Entry {
	name := path.Base(real)
	if real == root {
		name = "."
	}
	return workspace.Entry{
		Path:    trimRoot(real, root),
		Name:    name,
		Dir:     info.IsDir(),
		Size:    info.Size(),
		ModTime: info.ModTime(),
	}
}
