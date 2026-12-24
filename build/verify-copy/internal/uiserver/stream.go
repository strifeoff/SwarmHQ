package uiserver

// This file holds the Server-Sent Event plumbing: the writer that flushes every
// frame, and the streamer that forwards the fragments of one slot.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"

	"agentum/internal/core"
	"agentum/internal/orchestr"
)

// sseWriter writes Server-Sent Event frames and flushes after every one, so the
// interface sees the fragments as they arrive. It is safe for concurrent use:
// the slot goroutine streams the answer while the handler closes the stream.
type sseWriter struct {
	w      http.ResponseWriter
	flush  http.Flusher
	mu     sync.Mutex
	broken bool
}

// newSSEWriter prepares a response for streaming. It reports false when the
// response writer cannot flush, after answering the client with 500.
func newSSEWriter(w http.ResponseWriter) (*sseWriter, bool) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "потоковая отдача не поддерживается")
		return nil, false
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	return &sseWriter{w: w, flush: flusher}, true
}

// send writes one event with a JSON payload and flushes it. Once the client is
// gone every later call reports the same error without touching the connection.
func (s *sseWriter) send(event string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("uiserver: encode %s: %w", event, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken {
		return errors.New("uiserver: соединение уже закрыто")
	}
	if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", event, body); err != nil {
		s.broken = true
		return err
	}
	s.flush.Flush()
	return nil
}

// ping writes a comment frame, which keeps an idle stream alive without
// producing an event the interface would act on.
func (s *sseWriter) ping() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken {
		return errors.New("uiserver: соединение уже закрыто")
	}
	if _, err := io.WriteString(s.w, ": ping\n\n"); err != nil {
		s.broken = true
		return err
	}
	s.flush.Flush()
	return nil
}

// streamer returns the streamer of one slot: it forwards only the fragments of
// the question currently being followed in the interface, so the work of a
// background task never mixes into the answer on screen.
func (s *Server) streamer(role string) func(*orchestr.Task, core.StreamEvent) error {
	return func(task *orchestr.Task, ev core.StreamEvent) error {
		if task == nil || task.Source != SourceChat || task.Role != role {
			return nil
		}
		w := s.writer(role)
		if w == nil {
			return nil
		}
		switch ev.Kind {
		case core.EventText:
			if ev.Text == "" {
				return nil
			}
			return w.send("delta", map[string]string{"text": ev.Text})
		case core.EventToolCall:
			// Only the first fragment of a call carries its name.
			if ev.Name == "" {
				return nil
			}
			return w.send("tool", map[string]string{"name": ev.Name})
		default:
			// Tool results reach the interface through the event journal.
			return nil
		}
	}
}
