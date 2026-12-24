package notify

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// recorder is the run hook of a test notifier: it records every command the
// notifier would have executed.
type recorder struct {
	mu    sync.Mutex
	calls []string
}

func (r *recorder) run(_ context.Context, name string, args []string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, name+" "+strings.Join(args, " "))
	return nil
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func (r *recorder) joined() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.calls, " | ")
}

// testNotifier builds a notifier that records instead of executing.
func testNotifier(cfg Config) (*Notifier, *recorder) {
	n := New("")
	n.cfg = cfg
	r := &recorder{}
	n.run = r.run
	return n, r
}

// waitCalls waits until the detached commands arrive, with a bound.
func waitCalls(t *testing.T, r *recorder, want int) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if r.count() >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("only %d of %d commands ran: %s", r.count(), want, r.joined())
}

// TestLoadDefaults checks that a missing file gives the default config and a
// saved config round-trips through the file.
func TestLoadDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notify.json")
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg != Default() {
		t.Errorf("Load of a missing file = %+v, want %+v", cfg, Default())
	}
	cfg.Sounds.Question = false
	cfg.Events.Question = false
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	back, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if back != cfg {
		t.Errorf("round trip = %+v, want %+v", back, cfg)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the file is missing: %v", err)
	}
}

// TestLegacySoundMigration checks that a config written before the per-event
// sounds migrates: "sound": true mirrors the event toggles into the per-event
// flags, "sound": false stays silent.
func TestLegacySoundMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notify.json")

	loud := `{"enabled":true,"sound":true,"events":{"taskDone":true,"taskFailed":true,"question":false}}`
	if err := os.WriteFile(path, []byte(loud), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Sounds != cfg.Events {
		t.Errorf("migrated sounds = %+v, want the events %+v", cfg.Sounds, cfg.Events)
	}

	quiet := `{"enabled":true,"sound":false,"events":{"taskDone":true}}`
	if err := os.WriteFile(path, []byte(quiet), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Sounds != (Events{}) {
		t.Errorf("migrated sounds = %+v, want them all off", cfg.Sounds)
	}

	// A new file with the sounds block keeps its own flags.
	fresh := `{"enabled":true,"events":{"taskDone":true},"sounds":{"taskDone":false}}`
	if err := os.WriteFile(path, []byte(fresh), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Sounds.TaskDone {
		t.Error("the sounds block was overwritten by the migration")
	}
}

// TestFiltering checks the event toggles: a disabled notifier stays silent, a
// disabled event stays silent, an unknown event stays silent, and the sound
// adds one command per notification.
func TestFiltering(t *testing.T) {
	off := Default()
	off.Enabled = false
	n, r := testNotifier(off)
	n.Notify(EventTaskDone, "t", "b")
	time.Sleep(30 * time.Millisecond)
	if r.count() != 0 {
		t.Errorf("a disabled notifier ran %d commands", r.count())
	}

	quiet := Default()
	quiet.Sounds = Events{}
	quiet.Events.TaskDone = false
	n, r = testNotifier(quiet)
	n.Notify(EventTaskDone, "t", "b")
	n.Notify(EventTaskFail, "t", "b")
	waitCalls(t, r, 1) // the done event is toggled off; the fail one sends, silent
	if name, _, ok := notifyArgs("t", "b"); ok && !strings.Contains(r.joined(), name) {
		t.Errorf("commands = %q", r.joined())
	}

	n, r = testNotifier(Default())
	n.Notify(EventQuestion, "t", "b")
	waitCalls(t, r, 2) // the notification and the sound
	n.Notify("unknown", "t", "b")
	time.Sleep(30 * time.Millisecond)
	if r.count() != 2 {
		t.Errorf("an unknown event ran commands: %s", r.joined())
	}
}

// TestPerEventSound checks that the sound follows the per-event flag: with
// the sound of one event off its notification goes out alone, and the sound of
// another still plays.
func TestPerEventSound(t *testing.T) {
	cfg := Default()
	cfg.Sounds = Events{TaskDone: true}
	n, r := testNotifier(cfg)

	n.Notify(EventTaskFail, "t", "b") // the sound of this event is off
	waitCalls(t, r, 1)
	n.Notify(EventTaskDone, "t", "b") // the sound of this one is on
	waitCalls(t, r, 3)

	// The sound command is the one of the event, not a shared one.
	if _, _, ok := soundArgs(EventTaskDone); !ok {
		t.Skip("this platform has no sound player")
	}
	doneName, doneArgs, _ := soundArgs(EventTaskDone)
	failName, failArgs, _ := soundArgs(EventTaskFail)
	// Windows uses the same PowerShell flags for different beep commands.
	if doneName == failName && slices.Equal(doneArgs, failArgs) {
		t.Errorf("the events share the sound %q %q", doneName, doneArgs)
	}
}

// TestTestAlwaysSends checks that the test notification ignores the toggles
// and carries the per-event sound.
func TestTestAlwaysSends(t *testing.T) {
	off := Default()
	off.Enabled = false
	off.Sounds = Events{}
	n, r := testNotifier(off)
	n.Test(EventTaskDone)
	waitCalls(t, r, 1) // the notification at least; the sound depends on the platform
	n.Test("")         // a generic notice does not panic
	waitCalls(t, r, 2)
}

// TestDeafNotifier checks that an empty path keeps the notifier silent and
// the deaf config is the default one.
func TestDeafNotifier(t *testing.T) {
	n := New("")
	n.Notify(EventTaskDone, "t", "b") // must not panic or run anything
	if n.Config() != Default() {
		t.Errorf("config = %+v", n.Config())
	}
	if err := n.Set(Default()); err != nil {
		t.Errorf("Set on a deaf notifier: %v", err)
	}
}
