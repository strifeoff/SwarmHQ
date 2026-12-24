package core

import (
	"context"
	"errors"
	"sync"
	"time"
)

var (
	ErrFirstToken = errors.New("модель не начала ответ за отведённое время")
	ErrStreamIdle = errors.New("поток ответа модели остановился")
	ErrRunTimeout = errors.New("истекло время выполнения попытки")
)

// A zero total is intentional. Old roles without timing fields keep defaults.
func (l *RoleLimits) Timing() RoleLimits {
	defaults := DefaultRoleLimits()
	if l == nil {
		return defaults
	}
	v := *l
	if v.FirstTokenSec == 0 {
		v.FirstTokenSec = defaults.FirstTokenSec
	}
	if v.IdleSec == 0 {
		v.IdleSec = defaults.IdleSec
	}
	return v
}

func (l *RoleLimits) AttemptContext(parent context.Context) (context.Context, context.CancelFunc) {
	if l != nil && l.MaxRunSec > 0 {
		return context.WithTimeoutCause(parent, time.Duration(l.MaxRunSec)*time.Second, ErrRunTimeout)
	}
	return context.WithCancel(parent)
}

type streamKey struct{}
type streamWatch struct {
	mu       sync.Mutex
	timer    *time.Timer
	next     time.Time
	idle     time.Duration
	cause    error
	cancel   context.CancelCauseFunc
	activity func(string, int)
	stopped  bool
}

// WatchStream belongs to one model request. Tool execution between requests
// has its own deadline and never consumes the next first-token allowance.
func WatchStream(parent context.Context, l *RoleLimits, activity func(string, int)) (context.Context, context.CancelFunc) {
	v := l.Timing()
	return watchStream(parent, time.Duration(v.FirstTokenSec)*time.Second, time.Duration(v.IdleSec)*time.Second, activity)
}
func watchStream(parent context.Context, first, idle time.Duration, activity func(string, int)) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(parent)
	w := &streamWatch{next: time.Now().Add(first), idle: idle, cause: ErrFirstToken, cancel: cancel, activity: activity}
	w.mu.Lock()
	w.timer = time.AfterFunc(first, w.expire)
	w.mu.Unlock()
	return context.WithValue(ctx, streamKey{}, w), func() {
		w.mu.Lock()
		w.stopped = true
		w.timer.Stop()
		w.cancel(nil)
		w.mu.Unlock()
	}
}
func (w *streamWatch) expire() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped {
		return
	}
	if d := time.Until(w.next); d > 0 {
		// Only the deadline moves on each token. No timer allocation per fragment.
		w.timer.Reset(d)
		return
	}
	w.cancel(w.cause)
}
func StreamActivity(ctx context.Context, phase string, bytes int) {
	if ctx == nil {
		return
	}
	w, ok := ctx.Value(streamKey{}).(*streamWatch)
	if !ok {
		return
	}
	w.mu.Lock()
	if ctx.Err() != nil {
		w.mu.Unlock()
		return
	}
	next := time.Now().Add(w.idle)
	if next.Before(w.next) {
		w.timer.Reset(w.idle)
	}
	w.next = next
	w.cause = ErrStreamIdle
	w.mu.Unlock()
	if w.activity != nil {
		w.activity(phase, bytes)
	}
}
func StreamFragment(ctx context.Context, ev StreamEvent) {
	switch {
	case ev.Kind == EventText && ev.Text != "":
		StreamActivity(ctx, "writing", len(ev.Text))
	case ev.Kind == EventToolCall && (ev.Name != "" || ev.Arguments != "" || ev.ID != ""):
		StreamActivity(ctx, "tool", len(ev.Arguments))
	}
}

// For standalone clients with no role, keep a bounded wait for a silent server.
func GuardProvider(ctx context.Context, emit func(StreamEvent) error) (context.Context, func(StreamEvent) error, context.CancelFunc) {
	if ctx.Value(streamKey{}) != nil {
		return ctx, emit, func() {}
	}
	sub, stop := WatchStream(ctx, nil, nil)
	return sub, func(e StreamEvent) error { StreamFragment(sub, e); return emit(e) }, stop
}
