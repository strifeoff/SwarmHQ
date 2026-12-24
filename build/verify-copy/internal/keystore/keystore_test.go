package keystore

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestLoadMissing checks that a missing secrets file is an empty store.
func TestLoadMissing(t *testing.T) {
	s, err := Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Get("lan"); got != "" {
		t.Errorf("Get = %q, want empty", got)
	}
}

// TestSetGetRoundTrip stores a key, reloads from disk, and checks the value
// and the file permissions.
func TestSetGetRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Set("lan", "sk-strata-123"); err != nil {
		t.Fatal(err)
	}
	if err := s.Set("openai", "sk-openai-456"); err != nil {
		t.Fatal(err)
	}

	fresh, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := fresh.Get("lan"); got != "sk-strata-123" {
		t.Errorf("Get(lan) = %q", got)
	}
	if got := fresh.Get("openai"); got != "sk-openai-456" {
		t.Errorf("Get(openai) = %q", got)
	}

	// The file never holds anything but the keys, and stays owner-only.
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"version": 1`) || !strings.Contains(string(data), "sk-strata-123") {
		t.Errorf("file = %s", data)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dir, FileName))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v, want 0600", info.Mode().Perm())
		}
	}
}

// TestSetEmptyDeletes checks that an empty key removes the entry.
func TestSetEmptyDeletes(t *testing.T) {
	dir := t.TempDir()
	s, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Set("lan", "sk-x"); err != nil {
		t.Fatal(err)
	}
	if err := s.Set("lan", ""); err != nil {
		t.Fatal(err)
	}
	fresh, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := fresh.Get("lan"); got != "" {
		t.Errorf("Get after clearing = %q, want empty", got)
	}
	if err := s.Set("", "sk-x"); err == nil {
		t.Error("Set with an empty name succeeded")
	}
}

// TestLoadBroken checks that a broken or newer-than-supported file is an
// error instead of silent loss.
func TestLoadBroken(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte("{ не json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Error("broken file loaded without an error")
	}
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(`{"version":99,"keys":{"lan":"sk-x"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Error("future version loaded without an error")
	}
}
