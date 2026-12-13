package state

// This file checks that the contours keep their state apart: the stable
// contour in the classic .agentum directory, every other contour in its own
// .agentum-<contour> directory, and the sessions and journals of one contour
// never visible to another.

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentum/internal/agentlog"
	"agentum/internal/core"
)

// TestContourDirs checks the state directory each contour gets.
func TestContourDirs(t *testing.T) {
	root := "/tmp/ws"
	for _, contour := range []string{"", ContourStable, "stable"} {
		if got := Dir(root, contour); got != filepath.Join(root, ".agentum") {
			t.Errorf("Dir(root, %q) = %q, want the classic .agentum", contour, got)
		}
	}
	if got := Dir(root, "dev"); got != filepath.Join(root, ".agentum-dev") {
		t.Errorf("Dir(root, dev) = %q", got)
	}
	// The contour name becomes a single directory part: a hostile one is
	// sanitized instead of escaping the workspace.
	if got := Dir(root, "../../etc"); got != filepath.Join(root, ".agentum-.._.._etc") {
		t.Errorf("Dir(root, hostile) = %q", got)
	}
	if got := SanitizeContour("  "); got != ContourStable {
		t.Errorf("SanitizeContour(blank) = %q, want the stable contour", got)
	}
}

// TestContourStateIsolation checks that the journal and the sessions of one
// contour are invisible to the other: separate directories, and a session
// saved in one is refused by the other.
func TestContourStateIsolation(t *testing.T) {
	root := t.TempDir()
	history := []core.Message{{Role: "user", Content: "из dev-контура"}}

	if err := SaveSession(root, "dev", "worker", "lan/main", "local", history); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".agentum-dev", "sessions", "worker.json")); err != nil {
		t.Fatalf("the dev session was not saved: %v", err)
	}
	// The stable contour does not see it...
	if _, err := LoadSession(root, ContourStable, "worker"); err == nil {
		t.Error("the stable contour saw the session of the dev contour")
	}
	// ...and the dev contour does not see what the stable one saves.
	if err := SaveSession(root, ContourStable, "worker", "lan/main", "local", []core.Message{{Role: "user", Content: "из stable"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".agentum", "sessions", "worker.json")); err != nil {
		t.Fatalf("the stable session was not saved: %v", err)
	}
	got, err := LoadSession(root, "dev", "worker")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.History) != 1 || got.History[0].Content != "из dev-контура" {
		t.Errorf("the dev session changed: %+v", got.History)
	}

	// The journals are separate files too.
	for _, contour := range []string{ContourStable, "dev"} {
		writer, err := OpenJournalWriter(Dir(root, contour), 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := writer.Append(agentlog.Event{Seq: 1, Time: time.Now(), Slot: "s", Kind: agentlog.KindTurnStart, Payload: map[string]string{"contour": contour}}); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
	}
	stable, err := ReadJournal(JournalPath(root, ContourStable), 0)
	if err != nil {
		t.Fatal(err)
	}
	dev, err := ReadJournal(JournalPath(root, "dev"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(stable) != 1 || stable[0].Payload["contour"] != ContourStable {
		t.Errorf("the stable journal holds %+v", stable)
	}
	if len(dev) != 1 || dev[0].Payload["contour"] != "dev" {
		t.Errorf("the dev journal holds %+v", dev)
	}
}
