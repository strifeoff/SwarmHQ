package gateway

import (
	"fmt"
	"sync"
	"testing"
)

func TestKeysConcurrentStores(t *testing.T) {
	dir := t.TempDir()
	open := func() *Store {
		s, e := Open(dir, "")
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(s.Close)
		return s
	}
	a, b := open(), open()
	base := Principal{"lab", "node", "stable"}
	key, e := a.Change(base, false)
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	ctx := t.Context()
	for i, s := range []*Store{a, b} {
		wg.Go(func() {
			for j := 0; j < 20; j++ {
				p := Principal{"lab", "client", fmt.Sprintf("c%d", i)}
				k, err := s.Change(p, false)
				if err != nil {
					t.Error(err)
					return
				}
				if got, ok := a.lookup(ctx, hash(k)); !ok || got != p {
					t.Error("new key missing")
					return
				}
				if _, err = s.Change(p, true); err != nil {
					t.Error(err)
					return
				}
				if _, ok := b.lookup(ctx, hash(k)); ok {
					t.Error("revoked key accepted")
					return
				}
			}
		})
		wg.Go(func() {
			for range 100 {
				if got, ok := s.lookup(ctx, hash(key)); !ok || got != base {
					t.Error("lost concurrent key")
					return
				}
			}
		})
	}
	wg.Wait()
}
