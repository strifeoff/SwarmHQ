package gateway

import (
	"context"
	"errors"
	"maps"
	"sort"
	"strings"

	"agentum/internal/mesh"
)

// Pairing metadata uses reserved identities that Principal.valid can never authenticate.
// Keep both scopes and the device label in the same commit, including in file mode.
func (s *Store) withKeys(ctx context.Context, write bool, fn func(map[string]string) error) error {
	if s.db == nil {
		unlock, err := s.lockKeys(ctx, write)
		if err != nil {
			return err
		}
		defer unlock()
		m, err := s.keys()
		if err != nil {
			return err
		}
		if err = fn(m); err != nil || !write {
			return err
		}
		return s.write("keys.json", m)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if write {
		if _, err = tx.ExecContext(ctx, "LOCK TABLE agentum_keys IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return err
		}
	}
	rows, err := tx.QueryContext(ctx, "SELECT identity,digest FROM agentum_keys")
	if err != nil {
		return err
	}
	defer rows.Close()
	before := map[string]string{}
	for rows.Next() {
		var id, value string
		if err = rows.Scan(&id, &value); err != nil {
			return err
		}
		before[id] = value
	}
	if err = rows.Err(); err != nil {
		return err
	}
	after := maps.Clone(before)
	if err = fn(after); err != nil || !write {
		return err
	}
	for id := range before {
		if _, ok := after[id]; !ok {
			if _, err = tx.ExecContext(ctx, "DELETE FROM agentum_keys WHERE identity=$1", id); err != nil {
				return err
			}
		}
	}
	for id, v := range after {
		if before[id] != v {
			if _, err = tx.ExecContext(ctx, "INSERT INTO agentum_keys VALUES($1,$2) ON CONFLICT(identity) DO UPDATE SET digest=$2", id, v); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func ownerValue(p Principal, digest string) string { return "owner:" + hash(p.key()+":"+digest) }
func (s *Store) SetOwner(p Principal) error {
	if !p.valid() {
		return errors.New("invalid owner")
	}
	return s.withKeys(context.Background(), true, func(m map[string]string) error {
		d := m[p.key()]
		if d == "" {
			return errors.New("issue the device key first")
		}
		m[p.Group+"/owner"] = ownerValue(p, d)
		return nil
	})
}

func directory(m map[string]string, p Principal, owner bool) []mesh.Device {
	var list []mesh.Device
	ids := map[string]bool{}
	prefix := p.Group + "/"
	for k := range m {
		id, ok := strings.CutPrefix(k, prefix+"client/")
		if !ok && owner {
			id, ok = strings.CutPrefix(k, prefix+"node/")
		}
		if ok && mesh.Identifier.MatchString(id) {
			ids[id] = true
		}
	}
	for id := range ids {
		label, paired := m[prefix+"device/"+id]
		_, name, _ := strings.Cut(label, ":")
		list = append(list, mesh.Device{ID: id, Name: name, Paired: paired, Node: m[prefix+"node/"+id] != "", Client: m[prefix+"client/"+id] != ""})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	return list
}
