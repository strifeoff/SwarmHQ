package rollib

import (
	"os"
	"path/filepath"
	"testing"

	"agentum/internal/roles"
)

// TestLoadMissing checks that a missing library file is an empty catalog, not
// an error: the library is created on first use.
func TestLoadMissing(t *testing.T) {
	doc, err := Load(filepath.Join(t.TempDir(), "role-library.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Roles) != 0 {
		t.Errorf("missing library has %d roles, want 0", len(doc.Roles))
	}
}

// TestUpsertAddAndReplace checks that a new name is appended and an existing
// name is replaced, the order is kept, and the main flag is dropped.
func TestUpsertAddAndReplace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "role-library.json")

	if err := Upsert(path, []roles.Role{
		{Name: "оркестратор", Model: "lan/a", Main: true},
		{Name: "кодер", Model: "lan/b"},
	}); err != nil {
		t.Fatal(err)
	}
	doc, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Roles) != 2 {
		t.Fatalf("after first upsert: %d roles, want 2", len(doc.Roles))
	}
	if doc.Roles[0].Name != "оркестратор" || doc.Roles[0].Main {
		t.Errorf("first role = %+v, want оркестратор without main", doc.Roles[0])
	}

	// Replace the model of an existing role and append a new one.
	if err := Upsert(path, []roles.Role{
		{Name: "оркестратор", Model: "lan/new"},
		{Name: "поисковик", Model: "lan/c"},
		{Name: "  ", Model: "ignored"},
	}); err != nil {
		t.Fatal(err)
	}
	doc, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Roles) != 3 {
		t.Fatalf("after second upsert: %d roles, want 3", len(doc.Roles))
	}
	if doc.Roles[0].Model != "lan/new" {
		t.Errorf("replace failed: %q", doc.Roles[0].Model)
	}
	if doc.Roles[2].Name != "поисковик" {
		t.Errorf("append failed: %+v", doc.Roles[2])
	}
}

// TestSeedOnce checks that the library is filled from the role file only when
// it does not exist yet, and the main flag is dropped on the way in.
func TestSeedOnce(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "roles.json")
	lib := filepath.Join(dir, FileName)

	if err := roles.Save(source, roles.Doc{Roles: []roles.Role{
		{Name: "оркестратор", Model: "lan/a", Main: true},
		{Name: "кодер", Model: "lan/b"},
	}}); err != nil {
		t.Fatal(err)
	}

	if err := Seed(lib, source); err != nil {
		t.Fatal(err)
	}
	doc, err := Load(lib)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Roles) != 2 {
		t.Fatalf("seeded %d roles, want 2", len(doc.Roles))
	}
	for _, role := range doc.Roles {
		if role.Main {
			t.Errorf("seeded role %q keeps main", role.Name)
		}
	}

	// A second seed must not touch the library, even if the source changed.
	if err := roles.Save(source, roles.Doc{Roles: []roles.Role{{Name: "другая", Main: true}}}); err != nil {
		t.Fatal(err)
	}
	if err := Seed(lib, source); err != nil {
		t.Fatal(err)
	}
	doc, err = Load(lib)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Roles) != 2 || doc.Roles[0].Name != "оркестратор" {
		t.Errorf("reseed changed the library: %+v", doc.Roles)
	}
}

// TestSeedMissingSource checks that seeding from a missing or empty role file
// creates an empty catalog instead of failing.
func TestSeedMissingSource(t *testing.T) {
	dir := t.TempDir()
	lib := filepath.Join(dir, FileName)
	if err := Seed(lib, filepath.Join(dir, "roles.json")); err != nil {
		t.Fatal(err)
	}
	if !Exists(lib) {
		t.Fatal("seed did not create the library file")
	}
	doc, err := Load(lib)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Roles) != 0 {
		t.Errorf("empty seed has %d roles", len(doc.Roles))
	}
}

// TestExists checks the file probe.
func TestExists(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	if Exists(path) {
		t.Error("missing file reported as existing")
	}
	if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !Exists(path) {
		t.Error("existing file reported as missing")
	}
}
