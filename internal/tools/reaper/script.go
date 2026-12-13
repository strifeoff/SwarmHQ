package reaper

// This file generates the ReaScript (Python) source of the project scripts
// and encodes OSC commands into UDP datagrams. Generation is pure: tests can
// check every script without REAPER.

import (
	"encoding/binary"
	"fmt"
	"math"
	"strings"
)

// ppq is the MIDI resolution the generated scripts work in, the REAPER default.
const ppq = 960

// midiNote is one note of a track: pitch, start and length in beats.
type midiNote struct {
	Pitch int
	Start float64
	Len   float64
}

// marker is one named point of the project timeline, in beats.
type marker struct {
	Beat float64
	Name string
}

// grooveHit is one hit of a drum pattern: step, pitch, and length in beats.
type grooveHit struct {
	Step  int
	Pitch int
	Len   float64
}

// renderJob describes what reaper_render writes.
type renderJob struct {
	Path       string
	Seconds    float64
	SampleRate float64
	Bits       int
	Channels   int
}

// pythonString quotes a text as one Python string literal.
func pythonString(text string) string {
	escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`).Replace(text)
	return `"` + escaped + `"`
}

// beatsToTicks converts beats to project ticks as an integer literal.
func beatsToTicks(beats float64) string {
	return fmt.Sprintf("%d", int64(math.Round(beats*ppq)))
}

// validateNotes checks a note list: the model gets a clear error, not a
// broken script.
func validateNotes(notes []midiNote) error {
	if len(notes) == 0 {
		return fmt.Errorf("нет ни одной ноты: передайте список notes")
	}
	if len(notes) > 512 {
		return fmt.Errorf("слишком много нот (%d): максимум 512", len(notes))
	}
	for i, note := range notes {
		if note.Pitch < 0 || note.Pitch > 127 {
			return fmt.Errorf("нота %d: pitch должен быть от 0 до 127, получено %d", i, note.Pitch)
		}
		if note.Start < 0 {
			return fmt.Errorf("нота %d: start не может быть отрицательным (%g)", i, note.Start)
		}
		if note.Len <= 0 {
			return fmt.Errorf("нота %d: length должен быть больше нуля (%g)", i, note.Len)
		}
	}
	return nil
}

// midiScript generates the ReaScript source that adds a MIDI track with the
// given notes and markers to the current project.
func midiScript(trackName string, notes []midiNote, markers []marker) string {
	var b strings.Builder
	b.WriteString("# Agentum: сгенерированный ReaScript. Запуск через скриптовый мост пака.\n")
	b.WriteString("import reaper\n\n")
	b.WriteString("proj = reaper.GetProject(0)\n")
	b.WriteString("if proj == -1:\n    raise SystemExit('REAPER: проект не открыт')\n")
	b.WriteString("track = reaper.CreateTrack(proj)\n")
	if trackName == "" {
		trackName = "Agentum MIDI"
	}
	fmt.Fprintf(&b, "reaper.SetMediaTrackInfo_Value(track, 'D_NAME', %s)\n", pythonString(trackName))
	b.WriteString("insert = reaper.CreateTrackMediaItem(proj, 0.0, -1)\n")
	b.WriteString("if insert == -1:\n    raise SystemExit('REAPER: не удалось создать item')\n")
	b.WriteString("\nnotes = [\n")
	for _, note := range notes {
		fmt.Fprintf(&b, "    (%d, %s, %s),\n", note.Pitch, beatsToTicks(note.Start), beatsToTicks(note.Len))
	}
	b.WriteString("]\n")
	b.WriteString("for pitch, start_ticks, length_ticks in notes:\n")
	b.WriteString("    reaper.MIDI_InsertNote(-1, 0, 0, 0, start_ticks, start_ticks + length_ticks, pitch, 100, True)\n")
	if len(markers) > 0 {
		b.WriteString("\nmarkers = [\n")
		for _, m := range markers {
			fmt.Fprintf(&b, "    (%s, %s),\n", beatsToTicks(m.Beat), pythonString(m.Name))
		}
		b.WriteString("]\n")
		b.WriteString("for tick, name in markers:\n")
		b.WriteString("    reaper.AddProjectMarker(proj, 0, tick, -1, name)\n")
	}
	b.WriteString("\nreaper.UpdateArrange()\n")
	b.WriteString("print('готово: ' + str(len(notes)) + ' нот')\n")
	return b.String()
}

// grooveScript generates the ReaScript source that lays a drum pattern as a
// new track of MIDI notes.
func grooveScript(pattern string, hits []grooveHit, stepsPerBeat float64) string {
	var b strings.Builder
	b.WriteString("# Agentum: сгенерированный ReaScript (паттерн ударных). Запуск через скриптовый мост пака.\n")
	b.WriteString("import reaper\n\n")
	b.WriteString("proj = reaper.GetProject(0)\n")
	b.WriteString("if proj == -1:\n    raise SystemExit('REAPER: проект не открыт')\n")
	b.WriteString("track = reaper.CreateTrack(proj)\n")
	if pattern == "" {
		pattern = "Agentum groove"
	}
	fmt.Fprintf(&b, "reaper.SetMediaTrackInfo_Value(track, 'D_NAME', %s)\n", pythonString(pattern))
	b.WriteString("insert = reaper.CreateTrackMediaItem(proj, 0.0, -1)\n")
	b.WriteString("if insert == -1:\n    raise SystemExit('REAPER: не удалось создать item')\n")
	b.WriteString("\nhits = [\n")
	for _, hit := range hits {
		start := beatsToTicks(float64(hit.Step) / stepsPerBeat)
		length := beatsToTicks(hit.Len)
		fmt.Fprintf(&b, "    (%d, %s, %s),\n", hit.Pitch, start, length)
	}
	b.WriteString("]\n")
	b.WriteString("for pitch, start_ticks, length_ticks in hits:\n")
	b.WriteString("    reaper.MIDI_InsertNote(-1, 0, 0, 0, start_ticks, start_ticks + length_ticks, pitch, 100, True)\n")
	b.WriteString("\nreaper.UpdateArrange()\n")
	b.WriteString("print('готово: ' + str(len(hits)) + ' ударов')\n")
	return b.String()
}

// renderScript generates the ReaScript source that renders the project to one
// file.
func renderScript(job renderJob) string {
	var b strings.Builder
	b.WriteString("# Agentum: сгенерированный ReaScript (рендер проекта). Запуск через скриптовый мост пака.\n")
	b.WriteString("import reaper\n\n")
	b.WriteString("proj = reaper.GetProject(0)\n")
	b.WriteString("if proj == -1:\n    raise SystemExit('REAPER: проект не открыт')\n")
	fmt.Fprintf(&b, "out = %s\n", pythonString(job.Path))
	fmt.Fprintf(&b, "end = %g\n", job.Seconds)
	fmt.Fprintf(&b, "reaper.SetProjectRenderState(out, 0, end, %d, %d, %g)\n", job.Channels, job.Bits, job.SampleRate)
	b.WriteString("reaper.RenderProject(proj, 0, 0)\n")
	b.WriteString("print('рендер завершён')\n")
	return b.String()
}

// oscMessage encodes one OSC message: an address and float32 arguments, each
// part padded to a 4-byte boundary, the way the OSC 1.0 spec requires.
func oscMessage(address string, args ...float64) []byte {
	if !strings.HasPrefix(address, "/") || len(address) > 196 {
		address = "/" + strings.TrimPrefix(address, "/")
	}
	typestr := "," + strings.Repeat("f", len(args))
	if len(args) == 0 {
		typestr = ","
	}
	buf := make([]byte, 0, len(pad4(address))+len(pad4(typestr))+4*len(args))
	buf = append(buf, pad4(address)...)
	buf = append(buf, pad4(typestr)...)
	for _, arg := range args {
		var word [4]byte
		binary.BigEndian.PutUint32(word[:], math.Float32bits(float32(arg)))
		buf = append(buf, word[:]...)
	}
	return buf
}

// pad4 returns s padded with zero bytes to a multiple of four.
func pad4(s string) string {
	for len(s)%4 != 0 {
		s += "\x00"
	}
	return s
}
