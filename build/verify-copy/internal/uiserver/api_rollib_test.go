package uiserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentum/internal/roles"
)

// libraryFixture is a chat-mode fixture with a role file at path, so the role
// library lives next to it.
func libraryFixture(t *testing.T) (*fixture, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "roles.json")
	f := newFixture(t, nil, nil)
	f.server.roles = path
	return f, path
}

// decodeLibrary reads the /api/role-library payload.
func decodeLibrary(t *testing.T, body string) roleLibraryResponse {
	t.Helper()
	var out roleLibraryResponse
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode library: %v", err)
	}
	return out
}

// TestRoleLibrarySeedsFromRoles checks that the first pick fills the catalog
// from the role file, so the roles that already exist appear in the picker.
func TestRoleLibrarySeedsFromRoles(t *testing.T) {
	f, path := libraryFixture(t)
	if err := roles.Save(path, roles.Doc{Roles: []roles.Role{
		{Name: "оркестратор", Model: "demo/x", Main: true},
		{Name: "кодер", Model: "demo/y", Tools: []string{"search"}},
	}}); err != nil {
		t.Fatal(err)
	}

	status, body := f.get(t, "/api/role-library")
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	out := decodeLibrary(t, body)
	if len(out.Roles) != 2 {
		t.Fatalf("library has %d roles, want 2: %s", len(out.Roles), body)
	}
	byName := map[string]libraryRoleView{}
	for _, r := range out.Roles {
		byName[r.Name] = r
	}
	if byName["кодер"].Model != "demo/y" || len(byName["кодер"].Tools) != 1 {
		t.Errorf("кодер = %+v", byName["кодер"])
	}
	// The catalog file now exists next to the role file.
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), "role-library.json")); err != nil {
		t.Errorf("the library file was not created: %v", err)
	}
}

// TestRoleLibraryCollectsOnSave checks that saving the chat roles upserts them
// into the catalog, and that editing a role updates its catalog entry.
func TestRoleLibraryCollectsOnSave(t *testing.T) {
	f, _ := libraryFixture(t)

	// Save two roles; both must join the catalog.
	save := map[string]any{
		"roles": []map[string]any{
			{"name": "оркестратор", "model": "demo/x", "main": true},
			{"name": "кодер", "model": "demo/y"},
		},
	}
	if status, body := f.post(t, "/api/roles", save); status != 200 {
		t.Fatalf("save status = %d: %s", status, body)
	}
	status, body := f.get(t, "/api/role-library")
	if status != 200 {
		t.Fatalf("library status = %d: %s", status, body)
	}
	if out := decodeLibrary(t, body); len(out.Roles) != 2 {
		t.Fatalf("library has %d roles after save, want 2: %s", len(out.Roles), body)
	}

	// Edit the coder's model and save again; the catalog entry must follow.
	save["roles"] = []map[string]any{
		{"name": "оркестратор", "model": "demo/x", "main": true},
		{"name": "кодер", "model": "demo/new"},
	}
	if status, body := f.post(t, "/api/roles", save); status != 200 {
		t.Fatalf("edit status = %d: %s", status, body)
	}
	status, body = f.get(t, "/api/role-library")
	out := decodeLibrary(t, body)
	if len(out.Roles) != 2 {
		t.Fatalf("library has %d roles after edit, want 2 (no duplicate)", len(out.Roles))
	}
	for _, r := range out.Roles {
		if r.Name == "кодер" && r.Model != "demo/new" {
			t.Errorf("кодер model = %q, want demo/new", r.Model)
		}
	}
	// The catalog never carries the main flag.
	if strings.Contains(body, `"main":true`) {
		t.Errorf("the library carries a main flag: %s", body)
	}
}

// TestRoleLibrarySpecModeRefuses checks that the project mode, which keeps no
// library, refuses the endpoint instead of pretending.
func TestRoleLibrarySpecModeRefuses(t *testing.T) {
	f := rolesFixture(t) // RolesPath is empty: the specification owns the roles
	if status, _ := f.get(t, "/api/role-library"); status != 409 {
		t.Errorf("spec mode: status = %d, want 409", status)
	}
}

// TestRoleLibrarySaveChecks that the settings can write the catalog directly:
// an edited prompt lands on disk, a removed entry disappears, and the main
// flag is still never carried.
func TestRoleLibrarySave(t *testing.T) {
	f, path := libraryFixture(t)
	if err := roles.Save(path, roles.Doc{Roles: []roles.Role{
		{Name: "оркестратор", Model: "demo/x", Main: true},
		{Name: "поисковик", Model: "demo/y", Tools: []string{"web_search"}},
	}}); err != nil {
		t.Fatal(err)
	}
	if status, body := f.get(t, "/api/role-library"); status != 200 {
		t.Fatalf("seed status = %d: %s", status, body)
	}

	// Edit the searcher's prompt and drop the orchestrator in one save.
	save := map[string]any{
		"roles": []map[string]any{
			{"name": "поисковик", "model": "demo/y", "system": "ищи факты", "tools": []string{"web_search"}, "main": true},
		},
	}
	if status, body := f.post(t, "/api/role-library", save); status != 200 {
		t.Fatalf("save status = %d: %s", status, body)
	}
	_, body := f.get(t, "/api/role-library")
	out := decodeLibrary(t, body)
	if len(out.Roles) != 1 || out.Roles[0].Name != "поисковик" || out.Roles[0].System != "ищи факты" {
		t.Fatalf("library after save = %+v", out.Roles)
	}
	if strings.Contains(body, `"main":true`) {
		t.Errorf("the library carries a main flag: %s", body)
	}
	// The chat roles are untouched by a catalog save.
	doc, err := roles.Load(path)
	if err != nil || len(doc.Roles) != 2 {
		t.Errorf("role file changed by a catalog save: %v", err)
	}

	// A list without the roles key is refused, not saved as empty.
	if status, _ := f.post(t, "/api/role-library", map[string]any{}); status != 400 {
		t.Errorf("missing roles: status = %d, want 400", status)
	}
	// Duplicate names are refused too.
	dup := map[string]any{"roles": []map[string]any{
		{"name": "а"}, {"name": "а"},
	}}
	if status, _ := f.post(t, "/api/role-library", dup); status != 400 {
		t.Errorf("duplicates: status = %d, want 400", status)
	}
}

// TestRoleLibraryFreshChat checks that a chat without any role file still
// answers with an empty catalog instead of failing.
func TestRoleLibraryFreshChat(t *testing.T) {
	f, _ := libraryFixture(t) // no roles.json on disk yet
	status, body := f.get(t, "/api/role-library")
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	if out := decodeLibrary(t, body); len(out.Roles) != 0 {
		t.Errorf("fresh chat library has %d roles, want 0", len(out.Roles))
	}
}
