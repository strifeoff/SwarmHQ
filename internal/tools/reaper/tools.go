package reaper

// This file implements the REAPER tools: reaper_write_midi_track,
// reaper_add_groove, and reaper_render. Every tool generates a ReaScript,
// waits for the user's confirmation, and runs it through the pack's bridge.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"agentum/internal/core"
)

// decode unmarshals tool arguments into v, reporting a readable error.
func decode(v any, args json.RawMessage) error {
	if err := json.Unmarshal(args, v); err != nil {
		return fmt.Errorf("не разобраны аргументы: %w", err)
	}
	return nil
}

// writeMIDI adds a MIDI track with notes and markers.
type writeMIDI struct{ p *Pack }

func (writeMIDI) Name() string { return "reaper_write_midi_track" }

func (writeMIDI) Description() string {
	return "Добавить в проект REAPER MIDI-трек с нотами и маркерами (только после подтверждения пользователем). Аргументы: track — имя трека; notes — список {pitch (0-127), start, len} в долях; markers — необязательный список {beat, name}; timeout_seconds — лимит времени (по умолчанию 120)."
}

func (writeMIDI) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"track":           map[string]any{"type": "string", "description": "имя трека"},
			"notes":           map[string]any{"type": "array", "description": "список нот {pitch, start, len}", "items": map[string]any{"type": "object"}},
			"markers":         map[string]any{"type": "array", "description": "необязательный список маркеров {beat, name}", "items": map[string]any{"type": "object"}},
			"timeout_seconds": map[string]any{"type": "integer", "description": "лимит времени в секундах (по умолчанию 120)"},
		},
		"required": []string{"notes"},
	}
}

func (t writeMIDI) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Track string `json:"track"`
		Notes []struct {
			Pitch int     `json:"pitch"`
			Start float64 `json:"start"`
			Len   float64 `json:"len"`
		} `json:"notes"`
		Markers []struct {
			Beat float64 `json:"beat"`
			Name string  `json:"name"`
		} `json:"markers"`
		TimeoutSeconds int `json:"timeout_seconds"`
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	notes := make([]midiNote, 0, len(input.Notes))
	for _, note := range input.Notes {
		notes = append(notes, midiNote{Pitch: note.Pitch, Start: note.Start, Len: note.Len})
	}
	if err := validateNotes(notes); err != nil {
		return "", err
	}
	markers := make([]marker, 0, len(input.Markers))
	for _, m := range input.Markers {
		if m.Beat < 0 {
			return "", fmt.Errorf("маркер %q: beat не может быть отрицательным (%g)", m.Name, m.Beat)
		}
		markers = append(markers, marker{Beat: m.Beat, Name: m.Name})
	}
	approved, err := t.p.confirm(fmt.Sprintf("Запустить ReaScript в REAPER: %d нот, %d маркеров", len(notes), len(markers)))
	if err != nil {
		t.p.op("reaper_write_midi_track", "notes", "error")
		return "", fmt.Errorf("подтверждение: %w", err)
	}
	if !approved {
		t.p.op("reaper_write_midi_track", "notes", "denied")
		return "пользователь не подтвердил запуск скрипта REAPER", nil
	}
	script := midiScript(input.Track, notes, markers)
	out, err := t.p.runScript(ctx, "reaper_write_midi_track", script, t.p.timeoutFor(input.TimeoutSeconds))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("MIDI-трек добавлен (%d нот):\n%s", len(notes), out), nil
}

// addGroove lays a drum pattern on a new track.
type addGroove struct{ p *Pack }

func (addGroove) Name() string { return "reaper_add_groove" }

func (addGroove) Description() string {
	return "Добавить в проект REAPER барабанный паттерн (только после подтверждения пользователем). Аргументы: pattern — имя трека-паттерна; stepsPerBeat — шагов на долю (по умолчанию 4); hits — список {step, pitch, len} в долях; timeout_seconds — лимит времени (по умолчанию 120)."
}

func (addGroove) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"pattern":         map[string]any{"type": "string", "description": "имя трека-паттерна"},
			"stepsPerBeat":    map[string]any{"type": "number", "description": "шагов на долю (по умолчанию 4)"},
			"hits":            map[string]any{"type": "array", "description": "список ударов {step, pitch, len}", "items": map[string]any{"type": "object"}},
			"timeout_seconds": map[string]any{"type": "integer", "description": "лимит времени в секундах (по умолчанию 120)"},
		},
		"required": []string{"hits"},
	}
}

func (t addGroove) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Pattern      string  `json:"pattern"`
		StepsPerBeat float64 `json:"stepsPerBeat"`
		Hits         []struct {
			Step  int     `json:"step"`
			Pitch int     `json:"pitch"`
			Len   float64 `json:"len"`
		} `json:"hits"`
		TimeoutSeconds int `json:"timeout_seconds"`
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	stepsPerBeat := input.StepsPerBeat
	if stepsPerBeat <= 0 {
		stepsPerBeat = 4
	}
	if stepsPerBeat > 16 {
		return "", errors.New("stepsPerBeat должен быть не больше 16")
	}
	if len(input.Hits) == 0 {
		return "", errors.New("не передано ни одного удара: передайте список hits")
	}
	if len(input.Hits) > 512 {
		return "", errors.New("слишком много ударов: максимум 512")
	}
	hits := make([]grooveHit, 0, len(input.Hits))
	for _, hit := range input.Hits {
		if hit.Step < 0 {
			return "", fmt.Errorf("удар %d: step не может быть отрицательным (%d)", len(hits), hit.Step)
		}
		if hit.Pitch < 0 || hit.Pitch > 127 {
			return "", fmt.Errorf("удар %d: pitch должен быть от 0 до 127, получено %d", len(hits), hit.Pitch)
		}
		if hit.Len <= 0 {
			return "", fmt.Errorf("удар %d: len должен быть больше нуля (%g)", len(hits), hit.Len)
		}
		hits = append(hits, grooveHit{Step: hit.Step, Pitch: hit.Pitch, Len: hit.Len})
	}
	approved, err := t.p.confirm(fmt.Sprintf("Запустить ReaScript в REAPER: паттерн ударных, %d ударов", len(hits)))
	if err != nil {
		t.p.op("reaper_add_groove", "groove", "error")
		return "", fmt.Errorf("подтверждение: %w", err)
	}
	if !approved {
		t.p.op("reaper_add_groove", "groove", "denied")
		return "пользователь не подтвердил запуск скрипта REAPER", nil
	}
	script := grooveScript(input.Pattern, hits, stepsPerBeat)
	out, err := t.p.runScript(ctx, "reaper_add_groove", script, t.p.timeoutFor(input.TimeoutSeconds))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("паттерн добавлен (%d ударов):\n%s", len(hits), out), nil
}

// renderProject renders the project to one file.
type renderProject struct{ p *Pack }

func (renderProject) Name() string { return "reaper_render" }

func (renderProject) Description() string {
	return "Отрендерить проект REAPER в файл (только после подтверждения пользователем). Аргументы: path — путь файла результата; seconds — длительность в секундах; sampleRate — частота (по умолчанию 44100); bits — разрядность (16 или 24, по умолчанию 24); channels — каналов (1 или 2, по умолчанию 2). Результат — путь к файлу."
}

func (renderProject) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path":            map[string]any{"type": "string", "description": "путь файла результата"},
			"seconds":         map[string]any{"type": "number", "description": "длительность рендера в секундах"},
			"sampleRate":      map[string]any{"type": "number", "description": "частота дискретизации (по умолчанию 44100)"},
			"bits":            map[string]any{"type": "integer", "description": "разрядность 16 или 24 (по умолчанию 24)"},
			"channels":        map[string]any{"type": "integer", "description": "число каналов 1 или 2 (по умолчанию 2)"},
			"timeout_seconds": map[string]any{"type": "integer", "description": "лимит времени в секундах (по умолчанию 120)"},
		},
		"required": []string{"path", "seconds"},
	}
}

func (t renderProject) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Path           string  `json:"path"`
		Seconds        float64 `json:"seconds"`
		SampleRate     float64 `json:"sampleRate"`
		Bits           int     `json:"bits"`
		Channels       int     `json:"channels"`
		TimeoutSeconds int     `json:"timeout_seconds"`
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	path := strings.TrimSpace(input.Path)
	if path == "" {
		return "", errors.New("не передан аргумент path")
	}
	if strings.ContainsRune(path, 0) {
		return "", errors.New("недопустимый путь")
	}
	if input.Seconds <= 0 {
		return "", errors.New("seconds должен быть больше нуля")
	}
	if input.Seconds > 36000 {
		return "", errors.New("слишком долгий рендер: максимум 36000 секунд")
	}
	if input.SampleRate <= 0 {
		input.SampleRate = 44100
	}
	if input.Bits == 0 {
		input.Bits = 24
	}
	if input.Bits != 16 && input.Bits != 24 {
		return "", errors.New("bits должен быть 16 или 24")
	}
	if input.Channels == 0 {
		input.Channels = 2
	}
	if input.Channels != 1 && input.Channels != 2 {
		return "", errors.New("channels должен быть 1 или 2")
	}
	approved, err := t.p.confirm(fmt.Sprintf("Отрендерить проект REAPER в %s (%g секунд)", clip(path, 300), input.Seconds))
	if err != nil {
		t.p.op("reaper_render", path, "error")
		return "", fmt.Errorf("подтверждение: %w", err)
	}
	if !approved {
		t.p.op("reaper_render", path, "denied")
		return "пользователь не подтвердил рендер проекта", nil
	}
	job := renderJob{Path: path, Seconds: input.Seconds, SampleRate: input.SampleRate, Bits: input.Bits, Channels: input.Channels}
	out, err := t.p.runScript(ctx, "reaper_render", renderScript(job), t.p.timeoutFor(input.TimeoutSeconds))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("рендер завершён:\n%s\n%s%s", out, core.ArtifactMarker, path), nil
}
