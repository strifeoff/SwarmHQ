package projects

import (
	"os"
	"path/filepath"
	"testing"
)

func TestForeignProjectListWindows(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, FileName)
	const mac = `{"version":1,"current":"/Users/test/my app","projects":["/Users/test/my app"]}`
	if err := os.WriteFile(path, []byte(mac), 0600); err != nil {
		t.Fatal(err)
	}
	doc, local, err := LoadForHost(path, root)
	if err != nil || local == path || doc.Current != root || len(doc.Projects) != 1 {
		t.Fatal(doc, local, err)
	}
	other := t.TempDir()
	doc.SetCurrent(other)
	if err := Save(local, doc); err != nil {
		t.Fatal(err)
	}
	got, again, err := LoadForHost(path, root)
	if err != nil || local != again || got.Current != other {
		t.Fatal(got, again, err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != mac {
		t.Fatal("modified shared list", err)
	}
}
