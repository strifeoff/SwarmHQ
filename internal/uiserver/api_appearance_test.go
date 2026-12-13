package uiserver

// This file tests the appearance endpoints: the default look without a file,
// the clamping of a wild save, and the persistence across reads.

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
)

func TestAppearanceEndpoints(t *testing.T) {
	dir := t.TempDir()
	f := newFixture(t, nil, nil)
	path := filepath.Join(dir, "appearance.json")
	f.server.appearancePath = path

	// A run without a file answers the default look.
	status, body := f.get(t, "/api/appearance")
	if status != http.StatusOK {
		t.Fatalf("GET: status = %d: %s", status, body)
	}
	var def Appearance
	if err := json.Unmarshal([]byte(body), &def); err != nil {
		t.Fatal(err)
	}
	if def != DefaultAppearance() {
		t.Errorf("default = %+v", def)
	}

	// A wild save is clamped into the allowed ranges: a hand-edited file can
	// never break the interface.
	status, body = f.post(t, "/api/appearance", map[string]any{
		"scale": 9, "fontSize": 200, "fontUI": "comic", "fontCode": "wingdings",
	})
	if status != http.StatusOK {
		t.Fatalf("POST: status = %d: %s", status, body)
	}
	var saved struct {
		Note       string     `json:"note"`
		Appearance Appearance `json:"appearance"`
	}
	if err := json.Unmarshal([]byte(body), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Appearance.Scale != 1.5 || saved.Appearance.FontSize != 20 || saved.Appearance.FontUI != "mono" || saved.Appearance.FontCode != "menlo" {
		t.Errorf("normalized = %+v", saved.Appearance)
	}

	// The next read answers the clamped save: the look survives a restart.
	_, body = f.get(t, "/api/appearance")
	var read Appearance
	if err := json.Unmarshal([]byte(body), &read); err != nil {
		t.Fatal(err)
	}
	if read.Scale != 1.5 || read.FontSize != 20 {
		t.Errorf("read back = %+v", read)
	}
}
