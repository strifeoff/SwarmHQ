package uiserver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"agentum/internal/core"
	"agentum/internal/foundation"
)

type screenOptions struct {
	Role, Mode, Helper, Binding string
	JSON                        bool
}
type screenStatus struct {
	Role, Model, Mode, Phase, Message, Preview, Detail string
	Steps                                              int
	Serial                                             int64
	Stopped, Paused, Pending                           bool
	Events                                             []string
	X, Y, Width, Height                                int
}
type screenMonitor struct {
	lock        sync.Mutex
	status      screenStatus
	approved    int64
	generation  int64
	lastPointer [2]int32
	tracking    bool
	injecting   bool
}

func (h *teamMCP) desktop(grant string) *desktopTool {
	if value, ok := h.roles.Load(grant); ok {
		for _, tool := range value.([]core.Tool) {
			if d, ok := tool.(*desktopTool); ok {
				return d
			}
		}
	}
	return nil
}
func (d *desktopTool) record(phase, msg string) {
	m := &d.monitor
	m.lock.Lock()
	defer m.lock.Unlock()
	if d.stopped.Load() {
		return
	}
	m.recordLocked(phase, msg)
}
func (m *screenMonitor) recordLocked(phase, msg string) {
	m.status.Phase = phase
	m.status.Message = msg
	m.status.Events = append(m.status.Events, time.Now().Format("15:04:05")+"  "+msg)
	if len(m.status.Events) > 24 {
		m.status.Events = m.status.Events[1:]
	}
}
func (d *desktopTool) snapshot(preview bool) screenStatus {
	m := &d.monitor
	m.lock.Lock()
	defer m.lock.Unlock()
	s := m.status
	s.Events = append([]string(nil), s.Events...)
	if !preview {
		s.Preview = ""
	}
	if !s.Pending {
		s.Detail = ""
	}
	if d.stopped.Load() {
		s.Stopped = true
		s.Phase = "stopped"
		s.Message = "Управление завершено"
		s.Preview = ""
	} else if s.Paused {
		s.Phase = "pause"
		s.Message = "Пауза · управление у пользователя"
	}
	if s.Message == "" {
		s.Message = "Ожидание обращения к рабочему столу"
	}
	return s
}
func (d *desktopTool) command(action string, serial int64, preview bool) (screenStatus, error) {
	m := &d.monitor
	m.lock.Lock()
	var err error
	if action != "" {
		switch {
		case d.stopped.Load() || activeScreen.Load() != d:
			err = foundation.ErrConflict
		case action == "pause":
			m.status.Paused = true
			m.status.Pending = false
			m.generation++
		case action == "resume" && m.status.Paused:
			m.status.Paused = false
			m.status.Phase = "thinking"
			m.status.Message = "Продолжение · нужен новый снимок"
			m.tracking = false
		case action == "approve" && m.status.Pending && !m.status.Paused && m.status.Serial == serial:
			m.approved = serial
			m.status.Pending = false
			m.tracking = false
		default:
			err = foundation.ErrConflict
		}
	}
	m.lock.Unlock()
	return d.snapshot(preview), err
}
func (d *desktopTool) stop() {
	d.stopped.Store(true)
	m := &d.monitor
	m.lock.Lock()
	m.status.Preview = ""
	m.status.Detail = ""
	m.status.Pending = false
	m.status.Paused = false
	m.generation++
	m.lock.Unlock()
	activeScreen.CompareAndSwap(d, nil)
}
func (d *desktopTool) waitReady(ctx context.Context) error {
	for {
		if d.stopped.Load() || ctx.Err() != nil || time.Now().After(d.expires) || d.driver.emergency() {
			d.stop()
			return errors.New("Управление остановлено")
		}
		if !d.snapshot(false).Paused {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(80 * time.Millisecond):
		}
	}
}
func (d *desktopTool) fresh() bool {
	m := &d.monitor
	m.lock.Lock()
	defer m.lock.Unlock()
	return !d.stopped.Load() && !m.status.Paused && m.generation == d.generation
}
func (d *desktopTool) authorize(ctx context.Context, e inputEvent) error {
	label := map[string]string{"click": "Щелчок", "double": "Двойной щелчок", "right": "Контекстное меню", "move": "Перемещение", "drag": "Перетаскивание", "scroll": "Прокрутка", "key": "Клавиша", "type": "Ввод текста"}[e.Action]
	confirm := e.Action == "drag" || e.Action == "type" || e.Action == "click" || e.Action == "double" || e.Action == "right"
	if e.Action == "key" {
		label += " · " + e.Key
		confirm = strings.EqualFold(e.Key, "enter") || strings.EqualFold(e.Key, "space") || strings.EqualFold(e.Key, "backspace")
	}
	if e.X >= 0 {
		label += fmt.Sprintf(" · %d × %d", e.X, e.Y)
	}
	if e.Action == "drag" {
		label += fmt.Sprintf(" → %d × %d", e.ToX, e.ToY)
	}
	if e.Element != nil {
		name := d.controls[*e.Element-1].Name
		label += " · " + name
	}
	m := &d.monitor
	m.lock.Lock()
	if d.stopped.Load() || m.status.Paused || m.generation != d.generation {
		m.lock.Unlock()
		return errors.New("Управление прервано. Обновите кадр")
	}
	m.status.X = e.X
	m.status.Y = e.Y
	m.status.Serial++
	serial := m.status.Serial
	m.status.Pending = confirm && d.watch
	if m.status.Pending {
		m.recordLocked("confirm", "Разрешить? "+label)
	}
	if e.Action == "type" && m.status.Pending {
		m.status.Detail = "Ввести «" + e.Text + "»?"
	}
	m.lock.Unlock()
	if confirm && d.watch {
		defer func() { m.lock.Lock(); m.status.Pending = false; m.status.Detail = ""; m.lock.Unlock() }()
		for {
			if !d.fresh() || ctx.Err() != nil || time.Now().After(d.until) {
				return errors.New("Нет подтверждения. Запросите новый кадр")
			}
			m.lock.Lock()
			approved := m.approved == serial
			m.lock.Unlock()
			if approved {
				break
			}
			time.Sleep(40 * time.Millisecond)
		}
	}
	d.record("acting", label)
	if d.watch {
		time.Sleep(280 * time.Millisecond)
	}
	if !d.fresh() || ctx.Err() != nil {
		return errors.New("Действие прервано")
	}
	return nil
}
