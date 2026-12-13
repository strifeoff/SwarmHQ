// Package keystore holds the API keys of the providers in a local secrets
// file, so the interface can take a key pasted into a form without putting
// it into the settings file. The file lives inside the state directory, is
// versioned like the other state, and is written with owner-only permissions;
// the settings file itself never carries a secret.
package keystore

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

// FileName is the secrets file inside the state directory.
const FileName = "secrets.json"

// formatVersion is the version the secrets file carries; a reader refuses a
// higher one.
const formatVersion = 1

// Store is the key storage of one run: a map of provider name to API key,
// backed by the secrets file and safe for concurrent use.
type Store struct {
	path string
	mu   sync.Mutex
	keys map[string]string
}

// Load reads the secrets file of the state directory dir. A missing file is
// an empty store; a broken or newer-than-supported file is an error, so the
// caller can report it instead of silently losing keys.
func Load(dir string) (*Store, error) {
	s := &Store{path: filepath.Join(dir, FileName), keys: map[string]string{}}
	data, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("keystore: read %s: %w", s.path, err)
	}
	var doc struct {
		Version int               `json:"version"`
		Keys    map[string]string `json:"keys"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("keystore: decode %s: %w", s.path, err)
	}
	if doc.Version > formatVersion {
		return nil, fmt.Errorf("keystore: %s: версия %d выше поддерживаемой %d", s.path, doc.Version, formatVersion)
	}
	for name, key := range doc.Keys {
		if name != "" && key != "" {
			s.keys[name] = key
		}
	}
	return s, nil
}

// Get returns the key stored for one provider, empty when there is none.
func (s *Store) Get(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.keys[name]
}

// Set stores the key of one provider and persists the change; an empty key
// removes the entry, so the form can clear a stored key.
func (s *Store) Set(name, key string) error {
	if name == "" {
		return errors.New("keystore: empty provider name")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if key == "" {
		delete(s.keys, name)
	} else {
		s.keys[name] = key
	}
	return s.save()
}

// save writes the whole store to the file with owner-only permissions.
func (s *Store) save() error {
	doc := struct {
		Version int               `json:"version"`
		Keys    map[string]string `json:"keys"`
	}{Version: formatVersion, Keys: s.keys}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("keystore: mkdir: %w", err)
	}
	if err := os.WriteFile(s.path, data, 0o600); err != nil {
		return fmt.Errorf("keystore: write %s: %w", s.path, err)
	}
	// WriteFile keeps the permissions of an existing file; enforce them.
	return os.Chmod(s.path, 0o600)
}
