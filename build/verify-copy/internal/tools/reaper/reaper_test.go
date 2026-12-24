package reaper

// Tests for the REAPER pack. The generated scripts and the OSC encoding are
// checked as pure functions; the tools run against a fake runner, so no real
// REAPER is needed.

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"agentum/internal/agentlog"
	"agentum/internal/core"
)

// fakeRunner records the commands the pack runs.
type fakeRunner struct {
	mu    sync.Mutex
	calls []string
	out   string
	err   error
}

func (f *fakeRunner) Run(_ context.Context, name string, args []string, _ time.Duration) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	return f.out, f.err
}

func (f *fakeRunner) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// fakeSender records the OSC datagrams.
type fakeSender struct {
	mu   sync.Mutex
	sent []oscDatagram
	err  error
}

type oscDatagram struct {
	addr string
	data []byte
}

func (f *fakeSender) Send(addr string, data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.sent = append(f.sent, oscDatagram{addr, data})
	return nil
}

func (f *fakeSender) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

func yes(string) (bool, error) { return true, nil }

func no(string) (bool, error) { return false, nil }

func newPack(t *testing.T, runner Runner, sender osSender, approve Approve) (*Pack, *agentlog.Journal) {
	t.Helper()
	journal := agentlog.NewJournal(0)
	p := New(Config{ReaBin: "/usr/bin/reaper", Python: "python3"}, Options{Journal: journal, Approve: approve})
	p.runner = runner
	p.sender = sender
	return p, journal
}

func runTool(t *testing.T, tools []core.Tool, name, args string) (string, error) {
	t.Helper()
	for _, tool := range tools {
		if tool.Name() == name {
			return tool.Run(context.Background(), json.RawMessage(args))
		}
	}
	t.Fatalf("tool %q is not registered", name)
	return "", nil
}

func findEvent(events []agentlog.Event, kind string, pairs ...string) bool {
	for _, ev := range events {
		if ev.Kind != kind {
			continue
		}
		ok := true
		for i := 0; i+1 < len(pairs); i += 2 {
			if ev.Payload[pairs[i]] != pairs[i+1] {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func TestToolsRegistered(t *testing.T) {
	p, _ := newPack(t, &fakeRunner{}, &fakeSender{}, yes)
	tools := p.Tools()
	want := []string{"reaper_write_midi_track", "reaper_add_groove", "reaper_render", "reaper_osc_play", "reaper_osc_raw"}
	if len(tools) != len(want) {
		t.Fatalf("Tools() returned %d tools, want %d", len(tools), len(want))
	}
	for i, tool := range tools {
		if tool.Name() != want[i] {
			t.Errorf("tools[%d].Name() = %q, want %q", i, tool.Name(), want[i])
		}
		if tool.Description() == "" {
			t.Errorf("%s has no description", tool.Name())
		}
		if err := core.NewToolRegistry().Register(tool); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPythonString(t *testing.T) {
	if got := pythonString(`он "сказал" \ и \n перенос`); got != `"он \"сказал\" \\ и \\n перенос"` {
		t.Errorf("pythonString = %s", got)
	}
}

func TestBeatsToTicks(t *testing.T) {
	if got := beatsToTicks(1); got != "960" {
		t.Errorf("beatsToTicks(1) = %s", got)
	}
	if got := beatsToTicks(0.5); got != "480" {
		t.Errorf("beatsToTicks(0.5) = %s", got)
	}
}

func TestValidateNotes(t *testing.T) {
	if err := validateNotes(nil); err == nil {
		t.Error("empty notes accepted")
	}
	if err := validateNotes([]midiNote{{Pitch: 60, Start: 0, Len: 1}}); err != nil {
		t.Errorf("valid notes rejected: %v", err)
	}
	for _, bad := range []midiNote{
		{Pitch: 128, Start: 0, Len: 1},
		{Pitch: -1, Start: 0, Len: 1},
		{Pitch: 60, Start: -1, Len: 1},
		{Pitch: 60, Start: 0, Len: 0},
	} {
		if err := validateNotes([]midiNote{bad}); err == nil {
			t.Errorf("bad note %+v accepted", bad)
		}
	}
}

func TestMidiScript(t *testing.T) {
	notes := []midiNote{{Pitch: 60, Start: 0, Len: 0.5}, {Pitch: 62, Start: 0.5, Len: 0.5}}
	markers := []marker{{Beat: 0, Name: "intro"}, {Beat: 2, Name: "chorus"}}
	script := midiScript("Main", notes, markers)
	for _, want := range []string{
		"import reaper",
		"reaper.CreateTrack(proj)",
		`(60, 0, 480)`,
		`(62, 480, 480)`,
		"reaper.MIDI_InsertNote",
		`(0, "intro")`,
		`(1920, "chorus")`,
		"reaper.AddProjectMarker",
		`"Main"`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("midiScript misses %q", want)
		}
	}
	// An injected quote must not break the script.
	evil := midiScript(`х"у",`, notes, nil)
	if strings.Contains(evil, `"х"у"`) {
		t.Error("the track name is not escaped")
	}
}

func TestGrooveScript(t *testing.T) {
	hits := []grooveHit{{Step: 0, Pitch: 36, Len: 0.25}, {Step: 2, Pitch: 42, Len: 0.25}}
	script := grooveScript("Drums", hits, 4)
	for _, want := range []string{
		`(36, 0, 240)`,
		`(42, 480, 240)`,
		"reaper.MIDI_InsertNote",
		`"Drums"`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("grooveScript misses %q", want)
		}
	}
}

func TestRenderScript(t *testing.T) {
	job := renderJob{Path: "/tmp/out.wav", Seconds: 3.5, SampleRate: 48000, Bits: 24, Channels: 2}
	script := renderScript(job)
	for _, want := range []string{`"/tmp/out.wav"`, "end = 3.5", "reaper.RenderProject(proj, 0, 0)"} {
		if !strings.Contains(script, want) {
			t.Errorf("renderScript misses %q", want)
		}
	}
}

func TestOscMessage(t *testing.T) {
	msg := oscMessage("/play")
	if len(msg) != 12 { // "/play" + pad + ",f" + pad
		t.Fatalf("oscMessage(/play) length = %d", len(msg))
	}
	if string(msg[:5]) != "/play" {
		t.Errorf("address = %q", msg[:5])
	}
	// The address is padded to a 4-byte boundary, then the type tag.
	if msg[5] != 0 || msg[6] != 0 || msg[7] != 0 {
		t.Errorf("address is not padded: %x", msg[:8])
	}
	// The type tag of a message without arguments is a bare comma.
	if msg[8] != 0x2c || msg[9] != 0 || msg[10] != 0 || msg[11] != 0 {
		t.Errorf("type tag = % x", msg[8:12])
	}
	// With arguments the float follows the type tag, big endian.
	msg = oscMessage("/track/volume", 0.5)
	if len(msg) != 24 { // 16 address + 4 type + 4 float
		t.Fatalf("oscMessage length = %d", len(msg))
	}
	if got := math.Float32frombits(binary.BigEndian.Uint32(msg[20:])); got != 0.5 {
		t.Errorf("argument = %v", got)
	}
	// An address without the leading slash is fixed up.
	if msg := oscMessage("play"); msg[0] != '/' {
		t.Error("address is not fixed up")
	}
}

func TestWriteMIDITool(t *testing.T) {
	runner := &fakeRunner{out: "готово: 2 нот"}
	sender := &fakeSender{}
	p, journal := newPack(t, runner, sender, yes)
	out, err := runTool(t, p.Tools(), "reaper_write_midi_track",
		`{"track":"Main","notes":[{"pitch":60,"start":0,"len":0.5},{"pitch":62,"start":0.5,"len":0.5}],"markers":[{"beat":0,"name":"intro"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "MIDI-трек добавлен") {
		t.Errorf("output = %q", out)
	}
	if runner.count() != 1 {
		t.Errorf("runner calls = %d", runner.count())
	}
	if !findEvent(journal.Snapshot(), agentlog.KindCapabilityOp, "tool", "reaper_write_midi_track", "state", "done") {
		t.Error("the journal misses the run event")
	}
	// Invalid notes: a clear error, nothing runs.
	p2, _ := newPack(t, &fakeRunner{}, sender, yes)
	if _, err := runTool(t, p2.Tools(), "reaper_write_midi_track", `{"notes":[{"pitch":200,"start":0,"len":1}]}`); err == nil {
		t.Error("an out-of-range pitch was accepted")
	}
	if _, err := runTool(t, p2.Tools(), "reaper_write_midi_track", `{"notes":[]}`); err == nil {
		t.Error("empty notes were accepted")
	}
}

func TestGrooveTool(t *testing.T) {
	runner := &fakeRunner{out: "готово: 2 ударов"}
	p, _ := newPack(t, runner, &fakeSender{}, yes)
	out, err := runTool(t, p.Tools(), "reaper_add_groove",
		`{"pattern":"Drums","hits":[{"step":0,"pitch":36,"len":0.25},{"step":2,"pitch":42,"len":0.25}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "паттерн добавлен") {
		t.Errorf("output = %q", out)
	}
	if _, err := runTool(t, p.Tools(), "reaper_add_groove", `{"hits":[]}`); err == nil {
		t.Error("empty hits were accepted")
	}
	if _, err := runTool(t, p.Tools(), "reaper_add_groove", `{"stepsPerBeat":99,"hits":[{"step":0,"pitch":36,"len":1}]}`); err == nil {
		t.Error("stepsPerBeat > 16 was accepted")
	}
}

func TestRenderTool(t *testing.T) {
	runner := &fakeRunner{out: "рендер завершён"}
	p, journal := newPack(t, runner, &fakeSender{}, yes)
	out, err := runTool(t, p.Tools(), "reaper_render", `{"path":"/tmp/out.wav","seconds":3}`)
	if err != nil {
		t.Fatal(err)
	}
	paths := core.ExtractArtifacts(out)
	if len(paths) != 1 || paths[0] != "/tmp/out.wav" {
		t.Errorf("artifacts = %v, output = %q", paths, out)
	}
	if !findEvent(journal.Snapshot(), agentlog.KindCapabilityOp, "tool", "reaper_render", "state", "done") {
		t.Error("the journal misses the render event")
	}
	for _, bad := range []string{`{"path":"","seconds":3}`, `{"path":"/tmp/a.wav","seconds":0}`, `{"path":"/tmp/a.wav","seconds":3,"bits":8}`, `{"path":"/tmp/a.wav","seconds":3,"channels":5}`} {
		if _, err := runTool(t, p.Tools(), "reaper_render", bad); err == nil {
			t.Errorf("reaper_render accepted %s", bad)
		}
	}
}

func TestConfirmationAndMissing(t *testing.T) {
	runner := &fakeRunner{}
	// Refused: nothing runs.
	p, journal := newPack(t, runner, &fakeSender{}, no)
	out, err := runTool(t, p.Tools(), "reaper_write_midi_track", `{"notes":[{"pitch":60,"start":0,"len":1}]}`)
	if err != nil || !strings.Contains(out, "не подтвердил") {
		t.Errorf("refused = %q, %v", out, err)
	}
	if runner.count() != 0 {
		t.Error("a refused script must not run")
	}
	if !findEvent(journal.Snapshot(), agentlog.KindCapabilityOp, "tool", "reaper_write_midi_track", "state", "denied") {
		t.Error("the journal misses the denial")
	}
	// No confirmer: an error instead of a run.
	p2, _ := newPack(t, runner, &fakeSender{}, nil)
	if _, err := runTool(t, p2.Tools(), "reaper_write_midi_track", `{"notes":[{"pitch":60,"start":0,"len":1}]}`); err == nil {
		t.Error("a script ran without a confirmer")
	}
	// No REAPER configured: a clear message and a journal event.
	journal3 := agentlog.NewJournal(0)
	p3 := New(Config{}, Options{Journal: journal3, Approve: yes})
	p3.runner = runner
	_, err = runTool(t, p3.Tools(), "reaper_write_midi_track", `{"notes":[{"pitch":60,"start":0,"len":1}]}`)
	if err == nil || !strings.Contains(err.Error(), "REAPER не настроен") {
		t.Errorf("without REAPER = %v", err)
	}
	if !findEvent(journal3.Snapshot(), agentlog.KindCapabilityMissing, "tool", "reaper_write_midi_track") {
		t.Error("the journal misses the missing-REAPER event")
	}
}

func TestOscTools(t *testing.T) {
	sender := &fakeSender{}
	p, journal := newPack(t, &fakeRunner{}, sender, yes)
	out, err := runTool(t, p.Tools(), "reaper_osc_play", `{"command":"play"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "play") {
		t.Errorf("output = %q", out)
	}
	if sender.count() != 1 {
		t.Fatalf("datagrams = %d", sender.count())
	}
	if !findEvent(journal.Snapshot(), agentlog.KindCapabilityOp, "tool", "osc", "state", "done") {
		t.Error("the journal misses the osc event")
	}
	// A bad command never leaves.
	if _, err := runTool(t, p.Tools(), "reaper_osc_play", `{"command":"dance"}`); err == nil {
		t.Error("an unknown command was accepted")
	}
	if sender.count() != 1 {
		t.Error("an unknown command sent a datagram")
	}
	// Raw message with arguments.
	out, err = runTool(t, p.Tools(), "reaper_osc_raw", `{"address":"/track/volume","args":[0.5]}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "/track/volume") {
		t.Errorf("output = %q", out)
	}
	// Raw without the leading slash.
	if _, err := runTool(t, p.Tools(), "reaper_osc_raw", `{"address":"track"}`); err == nil {
		t.Error("an address without / was accepted")
	}
	// Refused.
	p2, _ := newPack(t, &fakeRunner{}, &fakeSender{}, no)
	if out, err := runTool(t, p2.Tools(), "reaper_osc_play", `{"command":"play"}`); err != nil || !strings.Contains(out, "не подтвердил") {
		t.Errorf("refused osc = %q, %v", out, err)
	}
	// Bad destination address.
	p3 := New(Config{OSCAddr: "bad address"}, Options{Approve: yes})
	p3.sender = &fakeSender{}
	if _, err := runTool(t, p3.Tools(), "reaper_osc_play", `{"command":"play"}`); err == nil {
		t.Error("a bad OSC address was accepted")
	}
	// Sender error: a clear message, not a crash.
	p4, journal4 := newPack(t, &fakeRunner{}, &fakeSender{err: errors.New("сеть недоступна")}, yes)
	if _, err := runTool(t, p4.Tools(), "reaper_osc_play", `{"command":"play"}`); err == nil {
		t.Error("a sender error was swallowed")
	}
	if !findEvent(journal4.Snapshot(), agentlog.KindCapabilityOp, "tool", "osc", "state", "error") {
		t.Error("the journal misses the osc error")
	}
}

func TestValidAddress(t *testing.T) {
	for _, bad := range []string{"", "host", "host:", ":9165", "http://host:9165", "host:9165/path", "hos t:9165"} {
		if err := validAddress(bad); err == nil {
			t.Errorf("validAddress(%q) accepted", bad)
		}
	}
	for _, good := range []string{"127.0.0.1:9165", "localhost:9165", "[::1]:9165"} {
		if err := validAddress(good); err != nil {
			t.Errorf("validAddress(%q) rejected: %v", good, err)
		}
	}
}

func TestShellQuote(t *testing.T) {
	if got := shellQuote("it's"); got != "'it'\\''s'" {
		t.Errorf("shellQuote = %q", got)
	}
}

func TestTimeoutCap(t *testing.T) {
	p, _ := newPack(t, &fakeRunner{}, &fakeSender{}, yes)
	if got := p.timeoutFor(999999); got != MaxTimeout {
		t.Errorf("timeoutFor = %s, want the %s cap", got, MaxTimeout)
	}
	if got := p.timeoutFor(0); got != DefaultTimeout {
		t.Errorf("timeoutFor(0) = %s, want the default", got)
	}
}

func TestCloseNoRemote(t *testing.T) {
	p, _ := newPack(t, &fakeRunner{}, &fakeSender{}, yes)
	if err := p.Close(); err != nil {
		t.Errorf("Close = %v", err)
	}
}

// TestOscToolsAreNotInternetTools locks in that the OSC tools stay on the
// local network: they must not be marked as internet tools, so a project data
// policy that closes the internet does not refuse them.
func TestOscToolsAreNotInternetTools(t *testing.T) {
	for _, tool := range []core.Tool{oscPlay{}, oscRaw{}} {
		if it, ok := tool.(core.InternetTooler); ok && it.Internet() {
			t.Errorf("%s is marked as an internet tool; OSC stays on the LAN", tool.Name())
		}
	}
}
