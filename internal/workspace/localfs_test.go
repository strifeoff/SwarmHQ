package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

// newFS creates a LocalFS over a fresh temporary directory.
func newFS(t *testing.T) (*LocalFS, string) {
	t.Helper()
	fs, err := NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return fs, fs.root
}

func TestNewLocalFSRejectsBadRoot(t *testing.T) {
	dir := t.TempDir()
	if _, err := NewLocalFS(filepath.Join(dir, "missing")); err == nil {
		t.Error("accepted a missing root")
	}
	file := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewLocalFS(file); err == nil {
		t.Error("accepted a file as the root")
	}
	if _, err := NewLocalFS("root\x00name"); err == nil {
		t.Error("accepted a root with NUL")
	}
}

func TestLocalFSReadWriteStatListRemove(t *testing.T) {
	fs, root := newFS(t)

	if err := fs.WriteFile("notes/a.txt", []byte("привет")); err != nil {
		t.Fatal(err)
	}
	// Parents are created automatically and the content round-trips.
	data, err := fs.ReadFile("notes/a.txt")
	if err != nil || string(data) != "привет" {
		t.Fatalf("ReadFile() = %q, %v", data, err)
	}
	// Overwriting replaces the content.
	if err := fs.WriteFile("notes/a.txt", []byte(" Novo")); err != nil {
		t.Fatal(err)
	}
	if data, err = fs.ReadFile("./notes/./a.txt"); err != nil || string(data) != " Novo" {
		t.Fatalf("ReadFile() after rewrite = %q, %v", data, err)
	}

	entry, err := fs.Stat("notes/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if entry.Path != "notes/a.txt" || entry.Name != "a.txt" || entry.Dir || entry.Size != 5 {
		t.Errorf("Stat() = %+v", entry)
	}
	rootEntry, err := fs.Stat(".")
	if err != nil || rootEntry.Path != "." || !rootEntry.Dir {
		t.Errorf("Stat(root) = %+v, %v", rootEntry, err)
	}

	entries, err := fs.ListDir("")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "notes" || !entries[0].Dir || entries[0].Path != "notes" {
		t.Errorf("ListDir(root) = %+v", entries)
	}

	if err := fs.Remove("notes/a.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat("notes/a.txt"); err == nil {
		t.Error("the removed file is still there")
	}
	// Removing the root itself is refused.
	if err := fs.Remove("."); err == nil {
		t.Error("removed the workspace root")
	}
	if _, err := os.Stat(root); err != nil {
		t.Errorf("the root directory vanished: %v", err)
	}
}

func TestLocalFSRejectsEscapePaths(t *testing.T) {
	fs, root := newFS(t)
	outside := filepath.Join(filepath.Dir(root), "outside.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	attacks := []string{
		"../outside.txt",
		"../../etc/passwd",
		"notes/../../outside.txt",
		"notes/../../../outside.txt",
		"..",
		"../.",
		outside,
		filepath.Join(root, "..", filepath.Base(root)+"-evil", "x.txt"),
		"file\x00name",
	}
	for _, path := range attacks {
		if data, err := fs.ReadFile(path); err == nil {
			t.Errorf("ReadFile(%q) = %q, want an error", path, data)
		}
		if err := fs.WriteFile(path, []byte("x")); err == nil {
			t.Errorf("WriteFile(%q) succeeded", path)
		}
		if _, err := fs.ListDir(path); err == nil {
			t.Errorf("ListDir(%q) succeeded", path)
		}
		if _, err := fs.Stat(path); err == nil {
			t.Errorf("Stat(%q) succeeded", path)
		}
		if err := fs.Remove(path); err == nil {
			t.Errorf("Remove(%q) succeeded", path)
		}
	}
	// Nothing outside was created or touched.
	if data, err := os.ReadFile(outside); err != nil || string(data) != "secret" {
		t.Errorf("outside file changed: %q, %v", data, err)
	}
}

func TestLocalFSAbsolutePathsInsideRoot(t *testing.T) {
	fs, root := newFS(t)
	abs := filepath.Join(root, "deep", "f.txt")
	if err := fs.WriteFile(abs, []byte("ok")); err != nil {
		t.Fatal(err)
	}
	data, err := fs.ReadFile(abs)
	if err != nil || string(data) != "ok" {
		t.Fatalf("ReadFile(absolute inside root) = %q, %v", data, err)
	}
}

func TestLocalFSWriteRefusesDirectories(t *testing.T) {
	fs, _ := newFS(t)
	if err := os.Mkdir(filepath.Join(fs.root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fs.WriteFile("dir", []byte("x")); err == nil {
		t.Error("wrote over an existing directory")
	}
}
