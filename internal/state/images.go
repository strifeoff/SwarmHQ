package state

// The image store keeps the big attachments of a session history outside the
// session file: one data URL per file, named by the hash of its bytes. The
// session file then carries only the "state:image/<id>" reference, so the
// history of a conversation with photos stays readable and small, and the
// same picture attached twice is stored once.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// imageStoreRefPrefix marks the placeholder a session file carries in place of
// a data URL the store holds. A reader that does not know the prefix treats
// the value as an ordinary data URL, like before.
const imageStoreRefPrefix = "state:image/"

// imageStoreDir returns the directory the attached images of one contour live
// in.
func imageStoreDir(root, contour string) string {
	return filepath.Join(SessionsDir(root, contour), "images")
}

// imageStoreID names one stored image: the hash of its full data URL, so the
// same bytes never take two files.
func imageStoreID(data string) string {
	sum := sha256.Sum256([]byte(data))
	return hex.EncodeToString(sum[:])
}

// writeImageStore stores one data URL under its hash and returns the identifier
// the session file references. An existing file with the same content is kept.
func writeImageStore(root, contour, data string) (string, error) {
	id := imageStoreID(data)
	dir := imageStoreDir(root, contour)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("state: create image store: %w", err)
	}
	path := filepath.Join(dir, id)
	if _, err := os.Stat(path); err == nil {
		return id, nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(data), 0o644); err != nil {
		return "", fmt.Errorf("state: write image %s: %w", id, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return "", fmt.Errorf("state: replace image %s: %w", id, err)
	}
	return id, nil
}

// readImageStore returns the data URL one stored image holds.
func readImageStore(root, contour, id string) (string, error) {
	// The identifier is a hex hash; anything else cannot name a file.
	if id == "" || strings.Trim(id, "0123456789abcdef") != "" {
		return "", fmt.Errorf("state: image id %q is not a hash", id)
	}
	data, err := os.ReadFile(filepath.Join(imageStoreDir(root, contour), id))
	if err != nil {
		return "", fmt.Errorf("state: read image %s: %w", id, err)
	}
	return string(data), nil
}