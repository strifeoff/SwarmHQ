package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"agentum/internal/core"
	"agentum/internal/mesh"
	"agentum/internal/providers/openai"
)

type Gateway struct {
	pairing pairing
	store   *Store
	// Foreman is an explicitly selected node/provider/model. Each group can only use its own nodes.
	Foreman string
	mu      sync.Mutex
	nodes   map[string]*worker
	jobs    map[string]*job
	limits  map[string]*limit
}
type limit struct {
	since         time.Time
	count, active int
}
type worker struct {
	access  map[string][]string
	view    mesh.Node
	session string
	seen    time.Time
	signal  chan struct{}
	queue   []*job
}

func (w *worker) wake()      { close(w.signal); w.signal = make(chan struct{}) }
func (w *worker) live() bool { return time.Since(w.seen) < mesh.Lease }

type job struct {
	work        mesh.Work
	owner       *worker
	claimed     time.Time
	packets     chan mesh.Packet
	done        chan struct{}
	lost        chan struct{}
	lostOnce    sync.Once
	inbox       sync.Mutex
	next, total int
}

func New(store *Store) *Gateway {
	return &Gateway{store: store, nodes: map[string]*worker{}, jobs: map[string]*job{}, limits: map[string]*limit{}}
}

func (w *worker) allows(model mesh.Model, client string) bool {
	return !model.Cloud || slices.Contains(w.access[model.ID], client)
}

func (g *Gateway) catalog(p Principal) []mesh.Node {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := []mesh.Node{}
	for k, w := range g.nodes {
		if !strings.HasPrefix(k, p.Group+"/node/") {
			continue
		}
		n := w.view
		n.Models = nil
		for _, model := range w.view.Models {
			if w.allows(model, p.ID) {
				n.Models = append(n.Models, model)
			}
		}
		n.Online = w.live()
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
func (g *Gateway) register(p Principal, h mesh.Hello) (mesh.Ack, error) {
	ack := mesh.Ack{CloudAccess: true}
	if !mesh.Identifier.MatchString(h.Session) || len(h.Running) > 16 {
		return ack, errors.New("invalid session")
	}
	access := make(map[string][]string)
	if len(h.Cloud)+len(h.Node.Models) > 128 {
		return ack, errors.New("too many models")
	}
	for _, m := range h.Node.Models {
		if m.Cloud {
			return ack, errors.New("cloud model without permissions")
		}
	}
	for _, offer := range h.Cloud {
		if !offer.Model.Cloud || len(offer.Clients) == 0 || len(offer.Clients) > 128 {
			return ack, errors.New("invalid cloud offer")
		}
		for _, id := range offer.Clients {
			if !mesh.Identifier.MatchString(id) {
				return ack, errors.New("invalid client ID")
			}
		}
		access[offer.Model.ID] = offer.Clients
		h.Node.Models = append(h.Node.Models, offer.Model)
	}
	if err := h.Node.Validate(); err != nil {
		return ack, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	w := g.nodes[p.key()]
	if w != nil && w.session != h.Session && w.live() {
		return ack, errors.New("node ID in use by another instance")
	}
	if w == nil || w.session != h.Session {
		if w != nil {
			w.seen = time.Time{}
			w.wake()
		}
		w = &worker{session: h.Session, signal: make(chan struct{})}
		g.nodes[p.key()] = w
	}
	h.Node.ID = p.ID
	h.Node.Busy = w.view.Busy
	w.view = h.Node
	w.access = access
	w.seen = time.Now()
	ack.ID = p.ID
	// A lost poll response or exhausted upload retries leave no worker for this job.
	// Give in-flight claims time to appear in the heartbeat before retiring them.
	for _, j := range g.jobs {
		if j.owner == w && !j.claimed.IsZero() && time.Since(j.claimed) > 12*time.Second && !slices.Contains(h.Running, j.work.ID) {
			j.lostOnce.Do(func() { close(j.lost) })
		}
	}
	for _, id := range h.Running {
		if j := g.jobs[id]; j == nil || j.owner != w {
			ack.Cancel = append(ack.Cancel, id)
		}
	}
	w.wake()
	return ack, nil
}
func (g *Gateway) leave(p Principal, session string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if w := g.nodes[p.key()]; w != nil && w.session == session {
		w.seen = time.Time{}
		w.wake()
	}
}
func (g *Gateway) take(ctx context.Context, p Principal, session string) (*mesh.Work, error) {
	tick := time.NewTimer(mesh.Poll)
	defer tick.Stop()
	for {
		g.mu.Lock()
		w := g.nodes[p.key()]
		if w == nil || w.session != session || !w.live() {
			g.mu.Unlock()
			return nil, errors.New("register node first")
		}
		if !w.view.Paused && w.view.Busy < w.view.Limit && len(w.queue) > 0 {
			j := w.queue[0]
			w.queue = w.queue[1:]
			j.claimed = time.Now()
			w.view.Busy++
			g.mu.Unlock()
			return &j.work, nil
		}
		signal := w.signal
		g.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
			return nil, nil
		case <-signal:
		}
	}
}
func (g *Gateway) accept(ctx context.Context, p Principal, session, id string, packet mesh.Packet, size int) int {
	g.mu.Lock()
	w, j := g.nodes[p.key()], g.jobs[id]
	valid := w != nil && w.session == session && j != nil && j.owner == w && !j.claimed.IsZero() && w.live()
	g.mu.Unlock()
	if !valid {
		return 410
	}
	if len(packet.Events) > 256 || packet.Seq < 0 || len(packet.Error) > 300 {
		return 400
	}
	for _, ev := range packet.Events {
		if ev.Kind != core.EventText && ev.Kind != core.EventToolCall && ev.Kind != core.EventDone {
			return 400
		}
	}
	j.inbox.Lock()
	defer j.inbox.Unlock()
	if packet.Seq < j.next {
		return 204
	}
	if packet.Seq != j.next {
		return 409
	}
	if j.total+size > mesh.MaxReply {
		return 413
	}
	select {
	case <-ctx.Done():
		return 408
	case <-j.done:
		return 410
	case j.packets <- packet:
		j.total += size
		j.next++
		return 204
	}
}

type emitFunc func(core.StreamEvent) error

func (g *Gateway) infer(ctx context.Context, p Principal, req mesh.Request, emit emitFunc) (openai.Usage, error) {
	var u openai.Usage
	id, local, ok := strings.Cut(req.Model, "/")
	if !ok {
		return u, errors.New("specify node/provider/model from /v1/models")
	}
	target := Principal{p.Group, "node", id}
	req.Model = local
	g.mu.Lock()
	w := g.nodes[target.key()]
	if w == nil || !w.live() || w.view.Paused {
		g.mu.Unlock()
		return u, errors.New("selected node unavailable")
	}
	found := false
	for _, m := range w.view.Models {
		if m.ID == local && w.allows(m, p.ID) {
			if len(req.Tools) > 0 && !m.Tools {
				g.mu.Unlock()
				return u, errors.New("function calling not enabled for model")
			}
			found = true
			break
		}
	}
	if !found {
		g.mu.Unlock()
		return u, errors.New("model unavailable on selected node")
	}
	if len(w.queue) >= 16 || len(g.jobs) >= 128 {
		g.mu.Unlock()
		return u, errors.New("queue full")
	}
	j := &job{work: mesh.Work{ID: mesh.ID(), ClientID: p.ID, Request: req}, owner: w, packets: make(chan mesh.Packet, 4), done: make(chan struct{}), lost: make(chan struct{})}
	g.jobs[j.work.ID] = j
	w.queue = append(w.queue, j)
	w.wake()
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.jobs, j.work.ID)
		close(j.done)
		if !j.claimed.IsZero() {
			w.view.Busy--
		} else {
			for i, x := range w.queue {
				if x == j {
					w.queue = append(w.queue[:i], w.queue[i+1:]...)
					break
				}
			}
		}
		w.wake()
		g.mu.Unlock()
	}()
	waiting := time.NewTimer(40 * time.Second)
	defer waiting.Stop()
	check := time.NewTicker(2 * time.Second)
	defer check.Stop()
	var fallback int
	for {
		select {
		case <-ctx.Done():
			return u, ctx.Err()
		case <-j.lost:
			return u, errors.New("node lost the assigned job")
		case <-check.C:
			g.mu.Lock()
			alive := w.live()
			g.mu.Unlock()
			if !alive {
				return u, errors.New("node lost connection, ask orchestrator to reassign")
			}
		case <-waiting.C:
			g.mu.Lock()
			pending := j.claimed.IsZero()
			g.mu.Unlock()
			if pending {
				return u, errors.New("node queue timed out")
			}
		case packet := <-j.packets:
			if packet.Error != "" {
				return u, fmt.Errorf("node: %s", packet.Error)
			}
			for _, ev := range packet.Events {
				core.StreamFragment(ctx, ev)
				fallback += len(ev.Text) + len(ev.Arguments)
				if err := emit(ev); err != nil {
					return u, err
				}
			}
			if packet.Done {
				if packet.Usage != nil {
					u = *packet.Usage
				}
				if u.PromptTokens < 0 || u.CompletionTokens < 0 || u.PromptTokens > 100000000 || u.CompletionTokens > 100000000 {
					return openai.Usage{}, errors.New("invalid usage")
				}
				if u.PromptTokens+u.CompletionTokens == 0 {
					data, _ := json.Marshal(req.Messages)
					u.PromptTokens = (len(data) + 3) / 4
					u.CompletionTokens = (fallback + 3) / 4
				}
				add := Stats{1, int64(u.PromptTokens + u.CompletionTokens)}
				for _, who := range []Principal{p, target} {
					if _, err := g.store.stats(who, &add); err != nil {
						log.Print("cannot persist usage")
					}
				}
				log.Printf("finished job=%s group=%s client=%s node=%s tokens=%d", j.work.ID, p.Group, p.ID, id, add.Tokens)
				return u, nil
			}
		}
	}
}
