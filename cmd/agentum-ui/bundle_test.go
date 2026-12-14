package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBundlePreservesUserFiles(t *testing.T) {
	src := t.TempDir()
	dst := filepath.Join(t.TempDir(), "Application Support", "Agentum")
	for _, name := range []string{"settings.json", "roles.json"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte("default"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := initBundleData(src, dst); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "settings.json"), []byte("custom"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := initBundleData(src, dst); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"settings.json": "custom", "roles.json": "default"} {
		data, err := os.ReadFile(filepath.Join(dst, name))
		if err != nil || string(data) != want {
			t.Fatalf("%s = %q, %v", name, data, err)
		}
	}
}
