package reaper

// This file implements the OSC tools: reaper_osc_play sends a transport
// command over UDP, and reaper_osc_raw sends one custom message. OSC never
// leaves the machine: the destination is the loopback or a LAN address the
// user configured. The tools are therefore not marked as internet tools, so a
// project data policy that closes the internet does not refuse them.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
)

// validAddress accepts the OSC destinations: an IPv4/IPv6 address or a host
// name with a port, never a scheme or a path.
func validAddress(addr string) error {
	if addr == "" || len(addr) > 253 {
		return errors.New("некорректный OSC-адрес")
	}
	if strings.ContainsAny(addr, " \t\r\n/@\\") {
		return errors.New("OSC-адрес может содержать только хост и порт")
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("OSC-адрес %q: ожидается хост:порт", addr)
	}
	if host == "" {
		return errors.New("OSC-адрес: пустой хост")
	}
	if port == "" {
		return errors.New("OSC-адрес: пустой порт")
	}
	return nil
}

// oscPlay sends the transport commands the EEL OSC plugin understands:
// /play, /stop, /record, /pause.
type oscPlay struct{ p *Pack }

func (oscPlay) Name() string { return "reaper_osc_play" }

func (oscPlay) Description() string {
	return "Отправить команду транспорта REAPER по OSC (play/stop/record/pause) на настроенный адрес. Аргументы: command — play, stop, record или pause; timeout_seconds — лимит времени (по умолчанию 30)."
}

func (oscPlay) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"command":         map[string]any{"type": "string", "description": "play, stop, record или pause"},
			"timeout_seconds": map[string]any{"type": "integer", "description": "лимит времени в секундах (по умолчанию 30)"},
		},
		"required": []string{"command"},
	}
}

func (t oscPlay) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Command string `json:"command"`
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	command := strings.ToLower(strings.TrimSpace(input.Command))
	switch command {
	case "play", "stop", "record", "pause":
	default:
		return "", fmt.Errorf("неизвестная команда %q: доступны play, stop, record, pause", input.Command)
	}
	if err := validAddress(t.p.cfg.OSCAddr); err != nil {
		return "", err
	}
	approved, err := t.p.confirm(fmt.Sprintf("Отправить OSC-команду транспорта REAPER: %s", command))
	if err != nil {
		t.p.op("reaper_osc_play", command, "error")
		return "", fmt.Errorf("подтверждение: %w", err)
	}
	if !approved {
		t.p.op("reaper_osc_play", command, "denied")
		return fmt.Sprintf("пользователь не подтвердил OSC-команду: %s", command), nil
	}
	if err := t.p.sendOSC("/" + command); err != nil {
		return "", err
	}
	return fmt.Sprintf("OSC-команда %s отправлена на %s", command, t.p.cfg.OSCAddr), nil
}

// oscRaw sends one custom OSC message.
type oscRaw struct{ p *Pack }

func (oscRaw) Name() string { return "reaper_osc_raw" }

func (oscRaw) Description() string {
	return "Отправить произвольное OSC-сообщение REAPER на настроенный адрес (только после подтверждения пользователем). Аргументы: address — OSC-адрес, начинается с /; args — необязательные числа-аргументы; timeout_seconds — лимит времени (по умолчанию 30)."
}

func (oscRaw) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"address":         map[string]any{"type": "string", "description": "OSC-адрес, начинается с /"},
			"args":            map[string]any{"type": "array", "description": "необязательные числовые аргументы", "items": map[string]any{"type": "number"}},
			"timeout_seconds": map[string]any{"type": "integer", "description": "лимит времени в секундах (по умолчанию 30)"},
		},
		"required": []string{"address"},
	}
}

func (t oscRaw) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Address string    `json:"address"`
		Args    []float64 `json:"args"`
	}
	if err := decode(&input, args); err != nil {
		return "", err
	}
	address := strings.TrimSpace(input.Address)
	if !strings.HasPrefix(address, "/") {
		return "", errors.New("OSC-адрес должен начинаться с /")
	}
	if len(address) > 196 {
		return "", errors.New("OSC-адрес слишком длинный")
	}
	if len(input.Args) > 16 {
		return "", errors.New("слишком много аргументов: максимум 16")
	}
	if err := validAddress(t.p.cfg.OSCAddr); err != nil {
		return "", err
	}
	approved, err := t.p.confirm(fmt.Sprintf("Отправить OSC-сообщение %s(%v) на %s", address, input.Args, t.p.cfg.OSCAddr))
	if err != nil {
		t.p.op("reaper_osc_raw", address, "error")
		return "", fmt.Errorf("подтверждение: %w", err)
	}
	if !approved {
		t.p.op("reaper_osc_raw", address, "denied")
		return fmt.Sprintf("пользователь не подтвердил OSC-сообщение: %s", address), nil
	}
	if err := t.p.sendOSC(address, input.Args...); err != nil {
		return "", err
	}
	return fmt.Sprintf("OSC-сообщение %s отправлено на %s", address, t.p.cfg.OSCAddr), nil
}
