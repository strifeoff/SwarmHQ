package uiserver

// This file holds the live event feed of the interface.

import (
	"net/http"
	"time"
)

// handleEvents streams the journal of the run: the recent events first, then
// every event as it is recorded. The run_command questions travel on the same
// stream, so one connection feeds both the event feed and the confirmation
// dialog. An idle stream is kept alive with comment frames.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	sub := s.journal.Subscribe()
	if sub == nil {
		writeError(w, http.StatusServiceUnavailable, "журнал событий недоступен")
		return
	}
	defer sub.Unsubscribe()
	sw, ok := newSSEWriter(w)
	if !ok {
		return
	}
	recent := tail(s.journal.Snapshot(), replayEvents)
	if err := sw.send("ready", map[string]int{"replay": len(recent)}); err != nil {
		return
	}
	for _, ev := range recent {
		if err := sw.send("journal", ev); err != nil {
			return
		}
	}
	ping := time.NewTicker(eventPing)
	defer ping.Stop()
	for {
		select {
		case ev, open := <-sub.C():
			if !open {
				return
			}
			if err := sw.send("journal", ev); err != nil {
				return
			}
		case <-ping.C:
			if err := sw.ping(); err != nil {
				return
			}
		case <-r.Context().Done():
			return
		}
	}
}
