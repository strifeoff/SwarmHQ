package projects

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLoadSeedsFromInitial checks that a missing file is seeded from the
// initial workspace and written back, so the first start keeps that folder.
func TestLoadSeedsFromInitial(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	doc, err := Load(path, "/repo")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Current != "/repo" || len(doc.Projects) != 1 || doc.Projects[0] != "/repo" {
		t.Fatalf("seeded doc = %+v", doc)
	}
	// The file exists now and reads back the same.
	again, err := Load(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if again.Current != "/repo" || len(again.Projects) != 1 {
		t.Fatalf("reloaded doc = %+v", again)
	}
}

// TestLoadEmptyInitial checks that an empty initial workspace seeds an empty
// chat: no projects and the plain chat active.
func TestLoadEmptyInitial(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	doc, err := Load(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Current != "" || len(doc.Projects) != 0 {
		t.Fatalf("empty seed = %+v", doc)
	}
}

// TestLoadBrokenIsError checks that a foreign-version file is refused, not
// silently reset.
func TestLoadBrokenIsError(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(path, []byte(`{"version":99,"current":"","projects":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path, ""); err == nil {
		t.Error("a foreign-version file was accepted")
	}
}

// TestAddAndSetCurrent checks the list mutations: Add deduplicates, SetCurrent
// selects the plain chat with an empty path and adds a freshly typed folder.
func TestAddAndSetCurrent(t *testing.T) {
	doc := Doc{Version: Version}
	if !doc.Add("/a") {
		t.Error("Add(/a) = false, want true")
	}
	if doc.Add("/a") {
		t.Error("Add(/a) twice = true, want false")
	}
	doc.Add("/b")
	if len(doc.Projects) != 2 {
		t.Errorf("projects = %v, want two", doc.Projects)
	}
	if err := doc.Validate(); err != nil {
		t.Fatalf("validate after adds: %v", err)
	}

	doc.SetCurrent("/b")
	if doc.Current != "/b" {
		t.Errorf("current = %q, want /b", doc.Current)
	}
	// Selecting a folder that is not in the list adds it, keeping the doc valid.
	doc.SetCurrent("/c")
	if doc.Current != "/c" {
		t.Fatalf("after SetCurrent(/c): current = %q, want /c", doc.Current)
	}
	if found := contains(doc.Projects, "/c"); !found {
		t.Errorf("SetCurrent did not add /c: %v", doc.Projects)
	}
	if err := doc.Validate(); err != nil {
		t.Fatalf("validate after SetCurrent(/c): %v", err)
	}

	// The plain chat is the empty current.
	doc.SetCurrent("")
	if doc.Current != "" {
		t.Errorf("current = %q, want empty", doc.Current)
	}
}

// TestValidateRejectsBadCurrent checks that a current folder missing from the
// list is refused.
func TestValidateRejectsBadCurrent(t *testing.T) {
	doc := Doc{Version: Version, Current: "/x", Projects: []string{"/y"}}
	if err := doc.Validate(); err == nil {
		t.Error("a current folder missing from the list was accepted")
	}
}

// TestSaveRoundTrip writes the document and reads it back unchanged.
func TestSaveRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	doc := Doc{Version: Version, Current: "/b", Projects: []string{"/a", "/b"}}
	if err := Save(path, doc); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Current != doc.Current || strings.Join(got.Projects, ",") != strings.Join(doc.Projects, ",") {
		t.Errorf("round trip = %+v, want %+v", got, doc)
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
