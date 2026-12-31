package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"agentum/internal/core"
	"agentum/internal/mesh"
	"agentum/internal/providers/openai"
)

func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}
func fail(w http.ResponseWriter, status int, msg string) {
	respond(w, status, map[string]any{"error": map[string]string{"message": msg}})
}
func read(w http.ResponseWriter, r *http.Request, v any) int {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, mesh.MaxBody))
	if err != nil || json.Unmarshal(data, v) != nil {
		fail(w, 400, "invalid or oversized JSON")
		return -1
	}
	return len(data)
}

type endpoint func(http.ResponseWriter, *http.Request, Principal)

func (g *Gateway) authorize(kind string, fn endpoint) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || len(key) < 32 || len(key) > 160 {
			fail(w, 401, "API key required")
			return
		}
		p, ok := g.store.lookup(r.Context(), hash(key))
		if !ok || (kind != "device" && p.Kind != kind) {
			fail(w, 401, "invalid key or scope")
			return
		}
		g.mu.Lock()
		l := g.limits[p.key()]
		if l == nil {
			l = &limit{}
			g.limits[p.key()] = l
		}
		if time.Since(l.since) >= time.Minute {
			l.count = 0
			l.since = time.Now()
		}
		l.count++
		tooMany := l.count > 240 || l.active >= 12
		if kind == "node" {
			tooMany = l.count > 36000 || l.active >= 40
		}
		if tooMany {
			g.mu.Unlock()
			fail(w, 429, "request limit exceeded")
			return
		}
		l.active++
		g.mu.Unlock()
		defer func() { g.mu.Lock(); l.active--; g.mu.Unlock() }()
		fn(w, r, p)
	}
}
func (g *Gateway) Handler() http.Handler {
	mux := http.NewServeMux()
	g.pairRoutes(mux)
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Agentum-Cloud-Access", "1")
		respond(w, 200, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /v1/models", g.authorize("client", g.models))
	mux.HandleFunc("POST /v1/chat/completions", g.authorize("client", g.chat))
	mux.HandleFunc("GET /api/nodes", g.authorize("client", func(w http.ResponseWriter, r *http.Request, p Principal) { respond(w, 200, g.catalog(p)) }))
	mux.HandleFunc("GET /api/usage", g.authorize("client", func(w http.ResponseWriter, r *http.Request, p Principal) {
		v, err := g.store.stats(p, nil)
		if err != nil {
			fail(w, 500, "statistics unavailable")
			return
		}
		respond(w, 200, v)
	}))
	mux.HandleFunc("GET /api/node/check", g.authorize("node", func(w http.ResponseWriter, r *http.Request, p Principal) {
		respond(w, 200, mesh.Ack{ID: p.ID, CloudAccess: true})
	}))
	mux.HandleFunc("POST /api/node/heartbeat", g.authorize("node", func(w http.ResponseWriter, r *http.Request, p Principal) {
		var h mesh.Hello
		if read(w, r, &h) < 0 {
			return
		}
		ack, err := g.register(p, h)
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
		respond(w, 200, ack)
	}))
	mux.HandleFunc("POST /api/node/leave", g.authorize("node", func(w http.ResponseWriter, r *http.Request, p Principal) {
		g.leave(p, r.Header.Get("X-Node-Session"))
		w.WriteHeader(204)
	}))
	mux.HandleFunc("GET /api/node/next", g.authorize("node", func(w http.ResponseWriter, r *http.Request, p Principal) {
		job, err := g.take(r.Context(), p, r.Header.Get("X-Node-Session"))
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
		if job == nil {
			w.WriteHeader(204)
			return
		}
		// A node key may have been rotated while the poll was waiting.
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if current, ok := g.store.lookup(r.Context(), hash(key)); !ok || current != p {
			fail(w, 401, "node key revoked")
			return
		}
		respond(w, 200, job)
	}))
	mux.HandleFunc("POST /api/node/result/{id}", g.authorize("node", func(w http.ResponseWriter, r *http.Request, p Principal) {
		var packet mesh.Packet
		size := read(w, r, &packet)
		if size < 0 {
			return
		}
		w.WriteHeader(g.accept(r.Context(), p, r.Header.Get("X-Node-Session"), r.PathValue("id"), packet, size))
	}))
	return mux
}

func (g *Gateway) models(w http.ResponseWriter, r *http.Request, p Principal) {
	data := []map[string]any{}
	for _, n := range g.catalog(p) {
		if !n.Online || n.Paused {
			continue
		}
		for _, m := range n.Models {
			id := n.ID + "/" + m.ID
			data = append(data, map[string]any{"id": id, "object": "model", "owned_by": n.ID, "context_length": m.Context})
			if g.Foreman == id && m.Tools {
				data = append(data, map[string]any{"id": "orchestrator", "object": "model", "owned_by": "agentum", "context_length": m.Context})
			}
		}
	}
	respond(w, 200, map[string]any{"object": "list", "data": data})
}
func (g *Gateway) chat(w http.ResponseWriter, r *http.Request, p Principal) {
	var req mesh.Request
	if read(w, r, &req) < 0 {
		return
	}
	msgs, err := req.Decode()
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if req.Model == "orchestrator" && (g.Foreman == "" || len(req.Tools) > 0 || msgs[len(msgs)-1].Role != "user") {
		fail(w, 400, "orchestrator must be enabled and expects a user message without external tools")
		return
	}
	ctx, cancel := core.WatchStream(r.Context(), mesh.StreamLimits(), nil)
	defer cancel()
	id := "chatcmpl-" + mesh.ID()
	created := time.Now().Unix()
	envelope := func(kind string, choices any) map[string]any {
		return map[string]any{"id": id, "created": created, "object": "chat.completion" + kind, "model": req.Model, "choices": choices}
	}
	started := false
	send := func(v any) error {
		if !started {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("X-Accel-Buffering", "no")
			started = true
		}
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if _, err = fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return err
		}
		return http.NewResponseController(w).Flush()
	}
	var acc core.Accumulator
	finish := "stop"
	emit := func(e core.StreamEvent) error {
		// The server write deadline otherwise expires even during a healthy stream.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(mesh.Lifetime + time.Minute))
		if err := acc.Add(e); err != nil {
			return err
		}
		if e.Kind == core.EventDone {
			if e.FinishReason != "" {
				finish = e.FinishReason
			}
			return nil
		}
		if !req.Stream {
			return nil
		}
		delta := map[string]any{}
		if !started {
			delta["role"] = "assistant"
		}
		if e.Kind == core.EventToolCall {
			finish = "tool_calls"
			f := map[string]any{"arguments": e.Arguments}
			if e.Name != "" {
				f["name"] = e.Name
			}
			t := map[string]any{"index": e.Index, "type": "function", "function": f}
			if e.ID != "" {
				t["id"] = e.ID
			}
			delta["tool_calls"] = []any{t}
		} else {
			delta["content"] = e.Text
		}
		return send(envelope(".chunk", []any{map[string]any{"index": 0, "delta": delta, "finish_reason": nil}}))
	}
	var u openai.Usage
	if req.Model == "orchestrator" {
		if req.Stream {
			if send(envelope(".chunk", []any{map[string]any{"index": 0, "delta": map[string]string{"role": "assistant"}, "finish_reason": nil}})) != nil {
				return
			}
		}
		u, err = g.orchestrate(ctx, p, msgs, emit)
	} else {
		u, err = g.infer(ctx, p, req, emit)
	}
	msg, buildErr := acc.Message()
	if err == nil {
		err = buildErr
	}
	if err != nil {
		if started {
			_ = send(map[string]any{"error": map[string]string{"message": err.Error()}})
		} else {
			fail(w, 503, err.Error())
		}
		return
	}
	counts := map[string]int{"prompt_tokens": u.PromptTokens, "completion_tokens": u.CompletionTokens, "total_tokens": u.PromptTokens + u.CompletionTokens}
	if len(msg.ToolCalls) > 0 {
		finish = "tool_calls"
	}
	if req.Stream {
		end := envelope(".chunk", []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": finish}})
		end["usage"] = counts
		if send(end) == nil {
			fmt.Fprint(w, "data: [DONE]\n\n")
		}
	} else {
		out := envelope("", []any{map[string]any{"index": 0, "message": msg, "finish_reason": finish}})
		out["usage"] = counts
		respond(w, 200, out)
	}
}
