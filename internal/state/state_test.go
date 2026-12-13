package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentum/internal/agentlog"
	"agentum/internal/core"
)

func TestJournalAppendAndRead(t *testing.T) {
	dir := t.TempDir()
	writer, err := OpenJournalWriter(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	events := []agentlog.Event{
		{Seq: 1, Time: time.Now(), Slot: "orch", Kind: agentlog.KindTurnStart, Payload: map[string]string{"task": "t1"}},
		{Seq: 2, Time: time.Now(), Slot: "worker", Kind: agentlog.KindToolCall, Payload: map[string]string{"tool": "write_file"}},
	}
	for _, ev := range events {
		if err := writer.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Errorf("the second Close failed: %v", err)
	}
	got, err := ReadJournal(filepath.Join(dir, JournalName), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("ReadJournal returned %d events, want 2", len(got))
	}
	if got[0].Seq != 1 || got[0].Slot != "orch" || got[0].Kind != agentlog.KindTurnStart {
		t.Errorf("first event = %+v", got[0])
	}
	if got[0].Payload["task"] != "t1" || got[1].Payload["tool"] != "write_file" {
		t.Errorf("payloads did not survive: %+v", got)
	}
	// The file holds one record per line, each carrying the format version.
	data := mustRead(t, filepath.Join(dir, JournalName))
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if !strings.Contains(line, `"version":1`) {
			t.Errorf("journal line misses the version: %s", line)
		}
	}
}

func TestJournalAppendsAcrossRuns(t *testing.T) {
	dir := t.TempDir()
	first, err := OpenJournalWriter(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Append(agentlog.Event{Seq: 1, Time: time.Now(), Slot: "orch", Kind: agentlog.KindTurnStart}); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	// The next run appends to the same file instead of replacing it.
	second, err := OpenJournalWriter(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := second.Append(agentlog.Event{Seq: 2, Time: time.Now(), Slot: "orch", Kind: agentlog.KindTaskDone}); err != nil {
		t.Fatal(err)
	}
	got, err := ReadJournal(filepath.Join(dir, JournalName), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Seq != 1 || got[1].Seq != 2 {
		t.Errorf("events = %+v, want both runs in order", got)
	}
}

func TestJournalRotation(t *testing.T) {
	dir := t.TempDir()
	// A tiny limit: every few records force a rotation.
	writer, err := OpenJournalWriter(dir, 400)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	for i := 0; i < 20; i++ {
		ev := agentlog.Event{
			Seq:     int64(i + 1),
			Time:    time.Now(),
			Slot:    "worker",
			Kind:    agentlog.KindToolResult,
			Payload: map[string]string{"output": strings.Repeat("x", 200)},
		}
		if err := writer.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	// The rotated file exists and holds the older records; the fresh one is
	// within the limit.
	prev := filepath.Join(dir, JournalPrevName)
	if _, err := os.Stat(prev); err != nil {
		t.Fatalf("the rotated journal is missing: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, JournalName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > 400+1200 { // the limit, plus at most one oversized line
		t.Errorf("the fresh journal is %d bytes, want it near the 400-byte limit", info.Size())
	}
	got, err := ReadJournal(filepath.Join(dir, JournalName), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 || len(got) >= 20 {
		t.Errorf("the fresh journal holds %d events, want the ones after the rotation", len(got))
	}
	prevEvents, err := ReadJournal(prev, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(prevEvents) == 0 {
		t.Error("the rotated journal holds no events")
	}
}

func TestReadJournalSkipsBrokenLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, JournalName)
	body := `{"version":1,"seq":1,"time":"2025-01-01T00:00:00Z","slot":"orch","kind":"turn_start"}
not json at all
{"version":99,"seq":2,"slot":"orch","kind":"task_done"}
{"version":0,"seq":3,"slot":"orch","kind":"task_done"}
{"version":1,"seq":4,"time":"2025-01-01T00:00:01Z","slot":"worker","kind":"tool_call","payload":{"tool":"echo"}}
{"version":1,"seq":5,"slot":"orch","kind":"tra` // a torn last write
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ReadJournal(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Seq != 1 || got[1].Seq != 4 {
		t.Errorf("events = %+v, want only the two valid records", got)
	}
	// A missing file is the first run, not an error.
	got, err = ReadJournal(filepath.Join(dir, "nothing.jsonl"), 0)
	if err != nil || got != nil {
		t.Errorf("missing file: events %+v, err %v", got, err)
	}
}

func TestReadJournalLimit(t *testing.T) {
	dir := t.TempDir()
	writer, err := OpenJournalWriter(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if err := writer.Append(agentlog.Event{Seq: int64(i + 1), Time: time.Now(), Slot: "s", Kind: agentlog.KindTurnStart}); err != nil {
			t.Fatal(err)
		}
	}
	writer.Close()
	got, err := ReadJournal(filepath.Join(dir, JournalName), 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Seq != 4 || got[1].Seq != 5 {
		t.Errorf("limited read = %+v, want the 2 newest", got)
	}
}

func TestConcurrentAppend(t *testing.T) {
	dir := t.TempDir()
	writer, err := OpenJournalWriter(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	var group sync.WaitGroup
	for slot := 0; slot < 4; slot++ {
		group.Add(1)
		go func(name string) {
			defer group.Done()
			for i := 0; i < 25; i++ {
				if err := writer.Append(agentlog.Event{Seq: int64(i), Time: time.Now(), Slot: name, Kind: agentlog.KindTokensUsed}); err != nil {
					t.Error(err)
					return
				}
			}
		}(string(rune('a' + slot)))
	}
	group.Wait()
	got, err := ReadJournal(filepath.Join(dir, JournalName), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 100 {
		t.Errorf("journal holds %d events, want 100", len(got))
	}
	// Every line is one complete record: concurrent writes never interleave.
	for _, line := range strings.Split(string(mustRead(t, filepath.Join(dir, JournalName))), "\n") {
		if line == "" {
			continue
		}
		if !json.Valid([]byte(line)) {
			t.Errorf("concurrent writes interleaved: %s", line)
		}
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestSessionRoundTrip(t *testing.T) {
	dir := t.TempDir()
	history := []core.Message{
		{Role: "user", Content: "сделай отчёт"},
		{Role: "assistant", Content: "", ToolCalls: []core.ToolCall{{ID: "w1", Name: "write_file", Arguments: json.RawMessage(`{"path":"notes.md"}`)}}},
		{Role: "tool", ToolCallID: "w1", Content: "готово"},
		{Role: "user", Content: "смотри скриншот", Images: []string{"data:image/png;base64,AAAA"}},
		{Role: "assistant", Content: "вижу"},
	}
	if err := SaveSession(dir, "", "developer", "lan/main", "local", history); err != nil {
		t.Fatal(err)
	}
	got, err := LoadSession(dir, "", "developer")
	if err != nil {
		t.Fatal(err)
	}
	if got.Model != "lan/main" || got.Workspace != "local" {
		t.Errorf("session = %+v, want the model and the workspace kept", got)
	}
	if got.Updated.IsZero() {
		t.Error("the session carries no timestamp")
	}
	if len(got.History) != len(history) {
		t.Fatalf("history = %+v, want %d messages", got.History, len(history))
	}
	for i, want := range history {
		if got.History[i].Role != want.Role || got.History[i].Content != want.Content || got.History[i].ToolCallID != want.ToolCallID {
			t.Errorf("message %d = %+v, want %+v", i, got.History[i], want)
		}
		if len(got.History[i].Images) != len(want.Images) {
			t.Errorf("message %d images = %+v, want %+v", i, got.History[i].Images, want.Images)
		}
	}
	// The tool call survives with its arguments.
	calls := got.History[1].ToolCalls
	if len(calls) != 1 || calls[0].ID != "w1" || calls[0].Name != "write_file" || string(calls[0].Arguments) != `{"path":"notes.md"}` {
		t.Errorf("tool calls = %+v", calls)
	}
	// A missing session is an error the caller treats as a fresh start.
	if _, err := LoadSession(dir, "", "нет-такого"); err == nil {
		t.Error("a missing session was accepted")
	}
}

func TestSessionRefusesNewerVersion(t *testing.T) {
	dir := t.TempDir()
	path, err := SessionPath(dir, "", "worker")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"version":99,"updated":"2025-01-01T00:00:00Z","model":"lan/x","workspace":"local","history":[]}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSession(dir, "", "worker"); err == nil || !strings.Contains(err.Error(), "not supported") {
		t.Errorf("err = %v, want a version refusal", err)
	}
	// A corrupt file is refused too.
	if err := os.WriteFile(path, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSession(dir, "", "worker"); err == nil {
		t.Error("a corrupt session was accepted")
	}
}

func TestSessionPathSanitizesRole(t *testing.T) {
	dir := t.TempDir()
	path, err := SessionPath(dir, "", "../../etc/passwd")
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(SessionsDir(dir, ""), path)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(rel) != rel || !strings.HasSuffix(rel, ".json") {
		t.Errorf("the role escaped the sessions directory: %s", path)
	}
	if _, err := SessionPath(dir, "", ""); err == nil {
		t.Error("an empty role was accepted")
	}
	// Saving through a hostile role still stays inside the directory.
	if err := SaveSession(dir, "", "a/b", "m", "local", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(SessionsDir(dir, ""), "a_b.json")); err != nil {
		t.Errorf("the sanitized file is missing: %v", err)
	}
}

// TestPIDRoundTrip checks the record of a running interface: it is written
// into the state directory of the contour, read back, and removed.
func TestPIDRoundTrip(t *testing.T) {
	root := t.TempDir()
	pid, ok := ReadPID(root, ContourStable)
	if ok {
		t.Fatalf("ReadPID before writing = %d, %v", pid, ok)
	}
	if err := WritePID(root, ContourStable, 4321); err != nil {
		t.Fatal(err)
	}
	pid, ok = ReadPID(root, ContourStable)
	if !ok || pid != 4321 {
		t.Errorf("ReadPID = %d, %v; want 4321, true", pid, ok)
	}
	if err := RemovePID(root, ContourStable); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadPID(root, ContourStable); ok {
		t.Error("ReadPID after removing still reports a record")
	}
	// Removing a record that is already gone is not an error.
	if err := RemovePID(root, ContourStable); err != nil {
		t.Errorf("RemovePID without a record = %v", err)
	}
}

// TestPIDContoursStayApart checks that the contours keep their own records, and
// that a damaged or nonsensical record reads as no interface at all.
func TestPIDContoursStayApart(t *testing.T) {
	root := t.TempDir()
	if err := WritePID(root, ContourStable, 111); err != nil {
		t.Fatal(err)
	}
	if err := WritePID(root, "dev", 222); err != nil {
		t.Fatal(err)
	}
	if pid, ok := ReadPID(root, ContourStable); !ok || pid != 111 {
		t.Errorf("stable = %d, %v; want 111, true", pid, ok)
	}
	if pid, ok := ReadPID(root, "dev"); !ok || pid != 222 {
		t.Errorf("dev = %d, %v; want 222, true", pid, ok)
	}

	for _, broken := range []string{"", "мусор", "0", "-5", "  "} {
		if err := os.WriteFile(PIDPath(root, "dev"), []byte(broken), 0o644); err != nil {
			t.Fatal(err)
		}
		if pid, ok := ReadPID(root, "dev"); ok {
			t.Errorf("ReadPID(%q) = %d, true; want no record", broken, pid)
		}
	}
	// A non-positive identifier is refused at the door.
	if err := WritePID(root, "dev", 0); err == nil {
		t.Error("WritePID accepted a zero identifier")
	}
}
