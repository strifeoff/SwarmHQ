package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

// symlink creates a symlink and skips the test when the platform forbids it.
func symlink(t *testing.T, oldname, newname string) {
	t.Helper()
	if err := os.Symlink(oldname, newname); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
}

func TestLocalFSRejectsSymlinkEscape(t *testing.T) {
	fs, root := newFS(t)
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	// A symlink to a file outside the root.
	symlink(t, secret, filepath.Join(root, "leak.txt"))
	if _, err := fs.ReadFile("leak.txt"); err == nil {
		t.Error("read through a symlink to the outside")
	}
	if _, err := fs.Stat("leak.txt"); err == nil {
		t.Error("stat through a symlink to the outside")
	}

	// A symlink directory outside the root.
	symlink(t, outside, filepath.Join(root, "leakdir"))
	if _, err := fs.ReadFile("leakdir/secret.txt"); err == nil {
		t.Error("read through a symlink directory to the outside")
	}
	if err := fs.WriteFile("leakdir/new.txt", []byte("x")); err == nil {
		t.Error("wrote through a symlink directory to the outside")
	}
	if _, err := os.Stat(filepath.Join(outside, "new.txt")); err == nil {
		t.Error("a file appeared outside the root")
	}

	// A chain of symlinks that ends outside the root.
	symlink(t, secret, filepath.Join(root, "step1.txt"))
	symlink(t, filepath.Join(root, "step1.txt"), filepath.Join(root, "step2.txt"))
	if _, err := fs.ReadFile("step2.txt"); err == nil {
		t.Error("read through a symlink chain to the outside")
	}

	// A dangling symlink must not be turned into the file it points at.
	dangling := filepath.Join(root, "dangling.txt")
	symlink(t, filepath.Join(outside, "ghost.txt"), dangling)
	if err := fs.WriteFile("dangling.txt", []byte("x")); err == nil {
		t.Error("wrote through a dangling symlink")
	}
	if _, err := os.Stat(filepath.Join(outside, "ghost.txt")); err == nil {
		t.Error("the dangling symlink target was created")
	}

	// Nothing was written into the root beyond what the test created.
	if _, err := os.Stat(filepath.Join(root, "leak.txt")); err != nil {
		t.Errorf("expected the test symlink to exist: %v", err)
	}
}

func TestLocalFSAllowsSymlinksInsideRoot(t *testing.T) {
	fs, root := newFS(t)
	if err := fs.WriteFile("real.txt", []byte("inside")); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(root, "real.txt"), filepath.Join(root, "link.txt"))
	data, err := fs.ReadFile("link.txt")
	if err != nil || string(data) != "inside" {
		t.Fatalf("ReadFile(link inside root) = %q, %v", data, err)
	}

	symlink(t, "real.txt", filepath.Join(root, "relink.txt"))
	data, err = fs.ReadFile("relink.txt")
	if err != nil || string(data) != "inside" {
		t.Fatalf("ReadFile(relative link) = %q, %v", data, err)
	}

	// A directory symlink inside the root works for listing.
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fs.WriteFile("sub/x.txt", []byte("x")); err != nil {
		t.Fatal(err)
	}
	symlink(t, "sub", filepath.Join(root, "sublink"))
	entries, err := fs.ListDir("sublink")
	if err != nil || len(entries) != 1 || entries[0].Name != "x.txt" {
		t.Fatalf("ListDir(sublink) = %+v, %v", entries, err)
	}

	// WriteFile follows a symlink whose target resolves inside the root,
	// exactly like ReadFile does.
	if err := fs.WriteFile("link.txt", []byte("new")); err != nil {
		t.Fatal(err)
	}
	if data, _ := fs.ReadFile("real.txt"); string(data) != "new" {
		t.Errorf("the symlink target was not updated: %q", data)
	}
}

func TestLocalFSSymlinkLoop(t *testing.T) {
	fs, root := newFS(t)
	symlink(t, "loop", filepath.Join(root, "loop"))
	if _, err := fs.ReadFile("loop"); err == nil {
		t.Error("read through a symlink loop")
	}
	if err := fs.WriteFile("loop/f.txt", []byte("x")); err == nil {
		t.Error("wrote through a symlink loop")
	}
}
