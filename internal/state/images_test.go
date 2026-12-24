package state

// The image store: a big data URL leaves the session file and comes back whole,
// a small one stays inline, and a lost store file only drops its attachment.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentum/internal/core"
)

func TestSessionKeepsBigImagesOutOfTheFile(t *testing.T) {
	dir := t.TempDir()
	// A picture bigger than the inline limit: the session file must carry only
	// the store reference, and the load must bring the data URL back.
	big := "data:image/png;base64," + strings.Repeat("A", maxInlineImageURL)
	small := "data:image/png;base64,AAAA"
	history := []core.Message{
		{Role: "user", Content: "смотри", Images: []string{big, small}},
		{Role: "assistant", Content: "вижу"},
	}
	if err := SaveSession(dir, "", "worker", "lan/x", "local", history); err != nil {
		t.Fatal(err)
	}
	// The file itself holds no megabytes of base64.
	path, err := SessionPath(dir, "", "worker")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), big) {
		t.Error("the big data URL was written into the session file")
	}
	if !strings.Contains(string(data), imageStoreRefPrefix) {
		t.Error("the session file carries no store reference")
	}
	// The store holds the picture.
	entries, err := os.ReadDir(filepath.Join(SessionsDir(dir, ""), "images"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("image store = %v, %v, want exactly one stored image", entries, err)
	}
	// The round trip brings both images back whole.
	got, err := LoadSession(dir, "", "worker")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.History) != 2 {
		t.Fatalf("history = %+v", got.History)
	}
	images := got.History[0].Images
	if len(images) != 2 || images[0] != big || images[1] != small {
		t.Errorf("images = %+v, want the big one restored and the small one kept", images)
	}
}

func TestSessionDropsALostStoredImage(t *testing.T) {
	dir := t.TempDir()
	history := []core.Message{
		{Role: "user", Content: "смотри", Images: []string{"data:image/png;base64," + strings.Repeat("B", maxInlineImageURL)}},
	}
	if err := SaveSession(dir, "", "worker", "lan/x", "local", history); err != nil {
		t.Fatal(err)
	}
	// The store entry is gone; the load must drop that one attachment instead
	// of failing the whole history.
	if err := os.RemoveAll(filepath.Join(SessionsDir(dir, ""), "images")); err != nil {
		t.Fatal(err)
	}
	got, err := LoadSession(dir, "", "worker")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.History) != 1 || len(got.History[0].Images) != 0 {
		t.Errorf("history = %+v, want the question without the lost image", got.History)
	}
}