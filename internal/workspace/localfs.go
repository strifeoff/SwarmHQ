package workspace

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// LocalFS is a Workspace backed by a real directory tree. Every operation is
// confined to the root: paths may contain ".." and symlinks, but anything
// that resolves outside the root is rejected.
type LocalFS struct {
	root string
}

// NewLocalFS opens root as the workspace root. The root must exist and be a
// directory; symlinks in its path are resolved once, up front.
func NewLocalFS(root string) (*LocalFS, error) {
	if strings.ContainsRune(root, 0) {
		return nil, errors.New("workspace: root contains NUL")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("workspace: root %s: %w", root, err)
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("workspace: root %s: %w", root, err)
	}
	info, err := os.Stat(real)
	if err != nil {
		return nil, fmt.Errorf("workspace: root %s: %w", root, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("workspace: root %s is not a directory", root)
	}
	return &LocalFS{root: real}, nil
}

// Root returns the real, symlink-free root directory.
func (fs *LocalFS) Root() string { return fs.root }

// ReadFile returns the contents of a file inside the root.
func (fs *LocalFS) ReadFile(p string) ([]byte, error) {
	real, err := fs.resolve(p)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(real)
	if err != nil {
		return nil, fmt.Errorf("workspace: read %s: %w", p, err)
	}
	return data, nil
}

// WriteFile creates or overwrites a file, creating parent directories as
// needed. Symlinks are resolved like everywhere else: a link whose target
// stays inside the root is followed, while a dangling link is refused so it
// cannot be turned into the file it points at.
func (fs *LocalFS) WriteFile(p string, data []byte) error {
	real, err := fs.resolve(p)
	if err != nil {
		return err
	}
	if real == fs.root {
		return fmt.Errorf("workspace: %s is the workspace root", p)
	}
	if info, err := os.Lstat(real); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("workspace: %s is a symlink and cannot be written", p)
		}
		if info.IsDir() {
			return fmt.Errorf("workspace: %s is a directory", p)
		}
	}
	if err := os.MkdirAll(filepath.Dir(real), 0o755); err != nil {
		return fmt.Errorf("workspace: create parents of %s: %w", p, err)
	}
	if err := os.WriteFile(real, data, 0o644); err != nil {
		return fmt.Errorf("workspace: write %s: %w", p, err)
	}
	return nil
}

// ListDir returns the direct children of a directory, sorted by name.
func (fs *LocalFS) ListDir(p string) ([]Entry, error) {
	real, err := fs.resolve(p)
	if err != nil {
		return nil, err
	}
	items, err := os.ReadDir(real)
	if err != nil {
		return nil, fmt.Errorf("workspace: list %s: %w", p, err)
	}
	rel, err := filepath.Rel(fs.root, real)
	if err != nil {
		return nil, fmt.Errorf("workspace: list %s: %w", p, err)
	}
	entries := make([]Entry, 0, len(items))
	for _, item := range items {
		info, err := item.Info()
		if err != nil {
			continue // The entry vanished while listing.
		}
		entries = append(entries, fs.entry(rel, item.Name(), info))
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	return entries, nil
}

// Stat describes a file or directory inside the root.
func (fs *LocalFS) Stat(p string) (Entry, error) {
	real, err := fs.resolve(p)
	if err != nil {
		return Entry{}, err
	}
	info, err := os.Stat(real)
	if err != nil {
		return Entry{}, fmt.Errorf("workspace: stat %s: %w", p, err)
	}
	return fs.describe(real, info)
}

// describe builds an Entry for a resolved real path. The root itself is
// described as ".".
func (fs *LocalFS) describe(real string, info os.FileInfo) (Entry, error) {
	rel, err := filepath.Rel(fs.root, real)
	if err != nil {
		return Entry{}, fmt.Errorf("workspace: %s: %w", real, err)
	}
	entry := Entry{Path: filepath.ToSlash(rel), Dir: info.IsDir(), Size: info.Size(), ModTime: info.ModTime()}
	if entry.Path == "." {
		entry.Name = "."
	} else {
		entry.Name = filepath.Base(real)
	}
	return entry, nil
}

// Remove deletes a file, an empty directory, or a symlink inside the root.
// The workspace root itself cannot be removed.
func (fs *LocalFS) Remove(p string) error {
	real, err := fs.resolve(p)
	if err != nil {
		return err
	}
	if real == fs.root {
		return errors.New("workspace: the workspace root cannot be removed")
	}
	if err := os.Remove(real); err != nil {
		return fmt.Errorf("workspace: remove %s: %w", p, err)
	}
	return nil
}

// resolve maps a workspace path to a real path inside the root. It rejects
// ".." segments that climb above the root and absolute paths outside the
// root. Symlinks are followed, but the final resolved path must still be
// inside the root. An empty path or "." refers to the root.
func (fs *LocalFS) resolve(p string) (string, error) {
	if strings.ContainsRune(p, 0) {
		return "", errors.New("workspace: path contains NUL")
	}
	cleaned := filepath.Clean(filepath.FromSlash(p))
	if cleaned == "." || cleaned == "" {
		return fs.root, nil
	}
	if filepath.IsAbs(cleaned) {
		// An absolute path is accepted only when it stays inside the root.
		rel, err := filepath.Rel(fs.root, cleaned)
		if err != nil || !contained(rel) {
			return "", fs.escapeErr(p)
		}
		cleaned = rel
	}
	if !contained(cleaned) {
		return "", fs.escapeErr(p)
	}
	full := filepath.Join(fs.root, cleaned)
	real, err := fs.eval(full)
	if err != nil {
		return "", err
	}
	if !fs.inside(real) {
		return "", fs.escapeErr(p)
	}
	return real, nil
}

// contained reports whether a cleaned relative path stays inside the root.
func contained(rel string) bool {
	if rel == "" || rel == "." || rel == ".." || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// inside reports whether an absolute real path is the root or below it.
func (fs *LocalFS) inside(real string) bool {
	rel, err := filepath.Rel(fs.root, real)
	if err != nil {
		return false
	}
	return rel == "." || contained(rel)
}

// eval resolves symlinks in an existing path. When the tail of the path does
// not exist yet, the deepest existing ancestor is resolved and the missing
// components are appended literally, so writes can create new files without
// ever following an unresolved link component.
func (fs *LocalFS) eval(p string) (string, error) {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return fs.resolveFinal(real)
	}
	parent := filepath.Dir(p)
	if parent == p {
		return "", fmt.Errorf("workspace: cannot resolve %s", p)
	}
	real, err := fs.eval(parent)
	if err != nil {
		return "", err
	}
	return fs.resolveFinal(filepath.Join(real, filepath.Base(p)))
}

// resolveFinal follows one more level of symlinks at the end of an existing
// path. A dangling link stays as it is; WriteFile refuses to write through it.
func (fs *LocalFS) resolveFinal(p string) (string, error) {
	info, err := os.Lstat(p)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return p, nil
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real, nil
	}
	return p, nil
}

// escapeErr reports a path that leaves the workspace root.
func (fs *LocalFS) escapeErr(p string) error {
	return fmt.Errorf("workspace: %q escapes the workspace root", p)
}

// entry builds an Entry for a direct child of the directory rel, where rel
// is the slash-separated path of that directory inside the root.
func (fs *LocalFS) entry(rel, name string, info os.FileInfo) Entry {
	return Entry{
		Path:    path.Join(filepath.ToSlash(rel), name),
		Name:    name,
		Dir:     info.IsDir(),
		Size:    info.Size(),
		ModTime: info.ModTime(),
	}
}
