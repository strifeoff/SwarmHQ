package gateway

import (
	"context"
	"testing"
	"time"

	"agentum/internal/core"
	"agentum/internal/mesh"
)

func TestLeaseAndDelivery(t *testing.T) {
	store, err := Open(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	g := New(store)
	node := Principal{"lab", "node", "host"}
	user := Principal{"lab", "client", "alice"}
	h := mesh.Hello{Session: "first", Node: mesh.Node{Name: "home", Limit: 1, Models: []mesh.Model{{ID: "local/m"}}}}
	if _, err := g.register(node, h); err != nil {
		t.Fatal(err)
	}
	dup := h
	dup.Session = "other"
	if _, err := g.register(node, dup); err == nil {
		t.Fatal("duplicate node")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	req := mesh.Request{Model: "host/local/m"}
	launch := func(parent context.Context) (string, chan error) {
		done := make(chan error, 1)
		go func() {
			count := 0
			_, err := g.infer(parent, user, req, func(e core.StreamEvent) error {
				count++
				if count > 1 {
					t.Error("event replayed")
				}
				return nil
			})
			done <- err
		}()
		work, err := g.take(ctx, node, h.Session)
		if err != nil || work == nil {
			t.Fatal(err)
		}
		return work.ID, done
	}
	id, done := launch(ctx)
	packet := mesh.Packet{Events: []core.StreamEvent{{Kind: core.EventText, Text: "text"}}}
	if g.accept(ctx, node, "other", id, packet, 1) != 410 {
		t.Fatal("foreign session accepted")
	}
	if g.accept(ctx, node, h.Session, id, mesh.Packet{Seq: 2}, 1) != 409 {
		t.Fatal("out-of-order packet")
	}
	for range 2 {
		if g.accept(ctx, node, h.Session, id, packet, 1) != 204 {
			t.Fatal("retry not acknowledged")
		}
	}
	if g.accept(ctx, node, h.Session, id, mesh.Packet{Seq: 1, Done: true}, 1) != 204 {
		t.Fatal("cannot finish")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if s, err := store.stats(user, nil); err != nil || s.Requests != 1 {
		t.Fatal("usage mismatch", s, err)
	}
	child, stop := context.WithCancel(ctx)
	id, done = launch(child)
	stop()
	if err := <-done; err != context.Canceled {
		t.Fatal(err)
	}
	h.Running = []string{id}
	ack, err := g.register(node, h)
	if err != nil || len(ack.Cancel) != 1 || ack.Cancel[0] != id {
		t.Fatal(ack, err)
	}
	h.Running = nil
	id, done = launch(ctx)
	g.mu.Lock()
	g.jobs[id].claimed = time.Now().Add(-20 * time.Second)
	g.mu.Unlock()
	if _, err = g.register(node, h); err != nil {
		t.Fatal(err)
	}
	if e := <-done; e == nil || e == context.DeadlineExceeded {
		t.Fatal("lost job not retired")
	}
	h.Node.Paused = true
	if _, err = g.register(node, h); err != nil {
		t.Fatal(err)
	}
	if _, err := g.infer(ctx, user, req, nil); err == nil {
		t.Fatal("paused host accepted work")
	}
	g.mu.Lock()
	g.nodes[node.key()].seen = time.Now().Add(-2 * mesh.Lease)
	g.mu.Unlock()
	if g.catalog(user.Group)[0].Online {
		t.Fatal("old heartbeat still online")
	}
	if _, err := g.register(node, dup); err != nil {
		t.Fatal("cannot reconnect after timeout", err)
	}
}
