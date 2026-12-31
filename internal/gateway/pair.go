package gateway

import (
	"crypto/rand"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"agentum/internal/mesh"
)

type invitation struct {
	principal   Principal
	owner, mode string
	expires     time.Time
}
type pairing struct {
	sync.Mutex
	pending  map[string]invitation
	minute   time.Time
	attempts int
}

var noAccess = errors.New("access denied")
var invalidPair = errors.New("invalid pairing")

func (g *Gateway) pairRoutes(mux *http.ServeMux) {
	const path = "/api/node/pair/"
	mux.HandleFunc("POST "+path+"join", g.join)
	for _, op := range []string{"list", "invite", "cancel", "revoke"} {
		mux.HandleFunc("POST "+path+op, g.authorize("device", g.devices))
	}
}

func (g *Gateway) devices(w http.ResponseWriter, r *http.Request, p Principal) {
	var q mesh.PairRequest
	if read(w, r, &q) < 0 {
		return
	}
	op := strings.TrimPrefix(r.URL.Path, "/api/node/pair/")
	digest := hash(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	result := mesh.PairState{ID: p.ID}
	manager := &g.pairing
	manager.Lock()
	defer manager.Unlock()
	err := g.store.withKeys(r.Context(), op == "revoke", func(m map[string]string) error {
		if m[p.key()] != digest {
			return noAccess
		}
		owner := ownerValue(p, digest)
		result.Owner = m[p.Group+"/owner"] == owner
		if op == "list" {
			if result.Owner {
				if inv, ok := manager.pending[codeHash(q.Code)]; ok && inv.owner == owner && time.Now().Before(inv.expires) {
					result.Seconds = 1 + int(time.Until(inv.expires).Seconds())
				}
			}
			if result.Owner || p.Kind == "node" {
				result.Devices = directory(m, p, result.Owner)
			}
			return nil
		}
		if !result.Owner {
			return noAccess
		}
		switch op {
		case "invite":
			if !mesh.PairMode(q.Mode) {
				return invalidPair
			}
			if manager.pending == nil {
				manager.pending = map[string]invitation{}
			}
			now := time.Now()
			for k, v := range manager.pending {
				if v.owner == owner || !now.Before(v.expires) {
					delete(manager.pending, k)
				}
			}
			raw := strings.ToUpper(rand.Text()[:16])
			result.Code = "AGTM-" + raw[:4] + "-" + raw[4:8] + "-" + raw[8:12] + "-" + raw[12:]
			result.Seconds = 600
			manager.pending[hash("AGTM"+raw)] = invitation{p, owner, q.Mode, now.Add(10 * time.Minute)}
		case "cancel":
			k := codeHash(q.Code)
			if manager.pending[k].owner == owner {
				delete(manager.pending, k)
			}
		case "revoke":
			if !mesh.Identifier.MatchString(q.ID) || q.ID == p.ID || m[p.Group+"/device/"+q.ID] == "" {
				return invalidPair
			}
			for _, kind := range []string{"node", "client", "device"} {
				delete(m, p.Group+"/"+kind+"/"+q.ID)
			}
		}
		return nil
	})
	if err == noAccess {
		fail(w, 403, "owner required")
		return
	}
	if err == invalidPair {
		fail(w, 400, "invalid pairing request")
		return
	}
	if err != nil {
		fail(w, 503, "pairing unavailable")
		return
	}
	if op == "revoke" {
		g.disconnect(p.Group, q.ID)
	}
	respond(w, 200, result)
}

func codeHash(code string) string {
	return hash(strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(code))))
}
func (g *Gateway) join(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var q mesh.PairRequest
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	if read(w, r, &q) < 0 {
		return
	}
	q.Name = strings.TrimSpace(q.Name)
	if !mesh.PairMode(q.Mode) || len(q.Name) > 96 || q.Name == "" || strings.ContainsAny(q.Name, "\r\n\x00") {
		fail(w, 400, "invalid name or mode")
		return
	}
	manager := &g.pairing
	manager.Lock()
	defer manager.Unlock()
	now := time.Now()
	if now.Sub(manager.minute) >= time.Minute {
		manager.attempts = 0
		manager.minute = now
	}
	manager.attempts++
	if manager.attempts > 120 {
		fail(w, 429, "too many attempts")
		return
	}
	k := codeHash(q.Code)
	inv, ok := manager.pending[k]
	if !ok || !now.Before(inv.expires) {
		delete(manager.pending, k)
		fail(w, 410, "invalid or expired invite")
		return
	}
	if inv.mode != "mixed" && q.Mode != inv.mode {
		fail(w, 403, "mode not allowed")
		return
	}
	keys := mesh.PairKeys{ID: "pc-" + mesh.ID()[:16]}
	err := g.store.withKeys(r.Context(), true, func(m map[string]string) error {
		p := inv.principal
		group := p.Group
		if m[group+"/owner"] != inv.owner || m[p.key()] == "" || ownerValue(p, m[p.key()]) != inv.owner {
			return noAccess
		}
		for _, kind := range []string{"client", "node"} {
			key := group + "/" + kind + "/" + keys.ID
			if m[key] != "" {
				return invalidPair
			}
			if q.Mode == kind || q.Mode == "mixed" {
				secret := "ag_" + kind + "_" + mesh.ID() + mesh.ID()
				m[key] = hash(secret)
				if kind == "client" {
					keys.Client = secret
				} else {
					keys.Node = secret
				}
			}
		}
		m[group+"/device/"+keys.ID] = hash(group+"/"+keys.ID) + ":" + q.Name
		return nil
	})
	if err == noAccess {
		delete(manager.pending, k)
		fail(w, 410, "expired invite")
		return
	}
	if err != nil {
		fail(w, 503, "pairing unavailable")
		return
	}
	delete(manager.pending, k)
	respond(w, 200, keys)
}

func (g *Gateway) disconnect(group, id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for key, w := range g.nodes {
		if !strings.HasPrefix(key, group+"/node/") {
			continue
		}
		remove := key == group+"/node/"+id
		for _, j := range g.jobs {
			if j.owner == w && (remove || j.work.ClientID == id) {
				j.lostOnce.Do(func() { close(j.lost) })
			}
		}
		if remove {
			delete(g.nodes, key)
			w.seen = time.Time{}
			w.wake()
		}
	}
}
