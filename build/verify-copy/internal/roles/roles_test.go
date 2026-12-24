package roles

import (
	"os"
	"path/filepath"
	"testing"
)

// TestLoadStartsEmpty checks that a missing file is an empty document — a new
// chat starts with no roles — and that a broken file is an error, never a
// silent reset.
func TestLoadStartsEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	doc, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Roles) != 0 {
		t.Fatalf("roles = %d, want none on a fresh start", len(doc.Roles))
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the load wrote the file: %v", err)
	}

	// A foreign version is refused, not reset.
	if _, err := Parse([]byte(`{"version":99,"roles":[]}`)); err == nil {
		t.Error("Parse accepted a foreign version")
	}
	// A document without roles is valid to parse but invalid to save as a run:
	// the interface simply shows no cards.
	parsed, err := Parse([]byte(`{"version":1,"roles":[]}`))
	if err != nil {
		t.Errorf("an empty role list was refused: %v", err)
	}
	if len(parsed.Roles) != 0 {
		t.Errorf("roles = %d", len(parsed.Roles))
	}
}

// TestValidateRules checks the validation: names, duplicates, and the one-main
// rule (zero mains is allowed — the interface then talks to the first role).
func TestValidateRules(t *testing.T) {
	ok := Doc{Version: Version, Roles: []Role{{Name: "а", Main: true}, {Name: "б"}}}
	if err := ok.Validate(); err != nil {
		t.Errorf("valid doc refused: %v", err)
	}
	noMain := Doc{Version: Version, Roles: []Role{{Name: "а"}, {Name: "б"}}}
	if err := noMain.Validate(); err != nil {
		t.Errorf("a doc without a main was refused: %v", err)
	}
	for name, doc := range map[string]Doc{
		"no name":   {Version: Version, Roles: []Role{{Name: "  ", Main: true}}},
		"duplicate": {Version: Version, Roles: []Role{{Name: "а", Main: true}, {Name: "а"}}},
		"two main":  {Version: Version, Roles: []Role{{Name: "а", Main: true}, {Name: "б", Main: true}}},
	} {
		if err := doc.Validate(); err == nil {
			t.Errorf("%s: Validate accepted an invalid document", name)
		}
	}
}

// TestSaveRoundTrip writes the document, reads it back, and checks the file is
// complete after the write.
func TestSaveRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	doc := Doc{Version: Version, Roles: []Role{
		{Name: "оркестратор", Model: "lan/qwen3", Main: true},
		{Name: "кодер", Model: "lan/qwen3", Tools: []string{"search"}},
	}}
	if err := Save(path, doc); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Roles) != 2 || got.Roles[0].Name != "оркестратор" || !got.Roles[0].Main || got.Roles[1].Model != "lan/qwen3" {
		t.Errorf("round trip = %+v", got)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("the temporary file stayed behind: %v", err)
	}
}
