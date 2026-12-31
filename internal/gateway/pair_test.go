package gateway

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentum/internal/mesh"
)

func TestPairing(t *testing.T) {
	s, err := Open(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	owner := Principal{"home", "node", "pc1"}
	key, _ := s.Change(owner, false)
	other, _ := s.Change(Principal{"other", "node", "pc1"}, false)
	if err = s.SetOwner(owner); err != nil {
		t.Fatal(err)
	}
	g := New(s)
	h := g.Handler()
	post := func(op, token string, q mesh.PairRequest, out any) int {
		raw, _ := json.Marshal(q)
		req := httptest.NewRequest("POST", "/api/node/pair/"+op, strings.NewReader(string(raw)))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code == 200 && out != nil {
			if json.Unmarshal(w.Body.Bytes(), out) != nil {
				t.Error("bad response")
			}
		}
		return w.Code
	}
	var invite mesh.PairState
	request := mesh.PairRequest{Mode: "mixed"}
	if post("invite", other, request, nil) != 403 {
		t.Fatal("cross group invite")
	}
	issue := func() string {
		if post("invite", key, request, &invite) != 200 || invite.Code == "" || invite.Seconds != 600 {
			t.Fatal("issue failed")
		}
		return invite.Code
	}
	q := mesh.PairRequest{Name: "Test", Code: issue(), Mode: "mixed"}
	post("cancel", key, q, nil)
	if post("join", "", q, nil) != 410 {
		t.Fatal("cancelled code used")
	}
	q.Code = issue()
	inv := g.pairing.pending[codeHash(q.Code)]
	inv.expires = time.Now().Add(-time.Minute)
	g.pairing.pending[codeHash(q.Code)] = inv
	if post("join", "", q, nil) != 410 {
		t.Fatal("expired code used")
	}
	request.Mode = "node"
	q.Code = issue()
	if post("join", "", q, nil) != 403 {
		t.Fatal("escalated to mixed")
	}
	request.Mode = "mixed"
	code := issue()
	q.Mode = "node"
	if post("join", "", q, nil) != 410 {
		t.Fatal("superseded code used")
	}
	q.Mode = "mixed"
	q.Code = strings.ToLower(code)
	var count atomic.Int32
	var wg sync.WaitGroup
	var pair mesh.PairKeys
	var once sync.Once
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var keys mesh.PairKeys
			status := post("join", "", q, &keys)
			if status == 200 {
				count.Add(1)
				once.Do(func() { pair = keys })
			} else if status != 410 {
				t.Error(status)
			}
		}()
	}
	wg.Wait()
	if count.Load() != 1 || pair.Client == "" || pair.Node == "" || pair.Node == pair.Client {
		t.Fatal("invalid one-time exchange")
	}
	if post("invite", pair.Node, request, nil) != 403 || post("revoke", other, mesh.PairRequest{ID: pair.ID}, nil) != 403 {
		t.Fatal("owner scope")
	}
	for kind, token := range map[string]string{"node": pair.Node, "client": pair.Client} {
		if p, ok := s.lookup(t.Context(), hash(token)); !ok || p != (Principal{"home", kind, pair.ID}) {
			t.Fatal("wrong identity")
		}
	}
	if post("revoke", key, mesh.PairRequest{ID: pair.ID}, nil) != 200 {
		t.Fatal("revoke failed")
	}
	for _, token := range []string{pair.Node, pair.Client} {
		if _, ok := s.lookup(t.Context(), hash(token)); ok {
			t.Fatal("revoked credential valid")
		}
	}
	q.Code = issue()
	s.Change(owner, false)
	if post("join", "", q, nil) != 410 {
		t.Fatal("revoked inviter")
	}
}
