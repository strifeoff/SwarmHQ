package uiserver

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// TestSettingsRoundTrip reads the settings file through the interface, saves
// a new content, and checks that the file on disk and the journal follow.
func TestSettingsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	initial := `{"endpoint":"http://127.0.0.1:11434/v1","model":""}`
	if err := os.WriteFile(path, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	f := newFixtureSettings(t, nil, nil, path)

	// The current content comes back as it is.
	status, body := f.get(t, "/api/settings")
	if status != 200 {
		t.Fatalf("GET status = %d: %s", status, body)
	}
	var got struct {
		Path string `json:"path"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got.Text != initial || got.Path != path {
		t.Errorf("GET = %+v", got)
	}

	// A valid new content is saved, and the journal records it.
	fresh := `{"model":"lan/qwen3","providers":[{"name":"lan","endpoint":"http://127.0.0.1:1/v1"}]}`
	status, body = f.post(t, "/api/settings", map[string]string{"text": fresh})
	if status != 200 {
		t.Fatalf("POST status = %d: %s", status, body)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != fresh {
		t.Errorf("the file was not saved: %q, %v", data, err)
	}
	found := false
	for _, ev := range f.journal.Snapshot() {
		if ev.Kind == "settings_updated" && ev.Payload["path"] == path {
			found = true
		}
	}
	if !found {
		t.Error("the journal misses the settings_updated event")
	}
}

// TestSettingsRefusal checks the broken saves: invalid JSON never reaches the
// file, and a run without a settings path refuses both endpoints.
func TestSettingsRefusal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	initial := `{"endpoint":"http://127.0.0.1:11434/v1","model":""}`
	if err := os.WriteFile(path, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	f := newFixtureSettings(t, nil, nil, path)

	status, _ := f.post(t, "/api/settings", map[string]string{"text": "{ не json"})
	if status != 400 {
		t.Errorf("broken settings: status = %d, want 400", status)
	}
	status, _ = f.post(t, "/api/settings", map[string]string{"text": ""})
	if status != 400 {
		t.Errorf("empty settings: status = %d, want 400", status)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != initial {
		t.Errorf("the refused saves touched the file: %q, %v", data, err)
	}

	// Without a settings path both endpoints report that editing is unavailable.
	plain := newFixture(t, nil, nil)
	if status, _ := plain.get(t, "/api/settings"); status != 409 {
		t.Errorf("GET without a path: status = %d, want 409", status)
	}
	if status, _ := plain.post(t, "/api/settings", map[string]string{"text": "{}"}); status != 409 {
		t.Errorf("POST without a path: status = %d, want 409", status)
	}
}

// TestUseSwitchesSlotModel switches the model of a slot through the interface
// and checks the live model and the journal; an unknown slot or model is
// refused.
func TestUseSwitchesSlotModel(t *testing.T) {
	f := newFixture(t, nil, nil)

	status, body := f.post(t, "/api/use", map[string]string{"role": "chat", "model": "demo"})
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	slot, ok := f.project.Slot("chat")
	if !ok {
		t.Fatal("the slot is missing")
	}
	if slot.Model() != "demo" {
		t.Errorf("the slot model = %q", slot.Model())
	}
	found := false
	for _, ev := range f.journal.Snapshot() {
		if ev.Kind == "model_changed" && ev.Payload["model"] == "demo" {
			found = true
		}
	}
	if !found {
		t.Error("the journal misses the model_changed event")
	}
	if status, _ := f.post(t, "/api/use", map[string]string{"role": "нет", "model": "demo"}); status != 400 {
		t.Errorf("unknown slot: status = %d, want 400", status)
	}
	if status, _ := f.post(t, "/api/use", map[string]string{"role": "chat", "model": "неизвестная"}); status != 400 {
		t.Errorf("unknown model: status = %d, want 400", status)
	}
	if status, _ := f.post(t, "/api/use", map[string]string{"role": "chat", "model": ""}); status != 400 {
		t.Errorf("empty model: status = %d, want 400", status)
	}
}

// TestSettingsGuarded checks that the new endpoints sit behind the same
// session-token guard as everything else.
func TestSettingsGuarded(t *testing.T) {
	f := newFixture(t, nil, nil)
	resp, err := f.http.Client().Get(f.http.URL + "/api/settings")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status without a token = %d, want 401", resp.StatusCode)
	}
}
