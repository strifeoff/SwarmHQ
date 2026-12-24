// Package gateway coordinates authenticated model inference. Only identities
// and counters persist. The broker owns all transient data in memory.
package gateway

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agentum/internal/mesh"
	"github.com/gofrs/flock"
	_ "github.com/lib/pq"
)

type Principal struct{ Group, Kind, ID string }

func (p Principal) key() string { return p.Group + "/" + p.Kind + "/" + p.ID }
func (p Principal) valid() bool {
	return mesh.Identifier.MatchString(p.Group) && mesh.Identifier.MatchString(p.ID) && (p.Kind == "client" || p.Kind == "node")
}
func hash(token string) string { b := sha256.Sum256([]byte(token)); return hex.EncodeToString(b[:]) }

type Store struct {
	dir string
	db  *sql.DB
	mu  sync.Mutex
}

func Open(dir, dsn string) (*Store, error) {
	s := &Store{dir: dir}
	if dsn == "" {
		return s, os.MkdirAll(dir, 0700)
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(12)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS agentum_keys (
  identity text PRIMARY KEY, digest text UNIQUE NOT NULL);
  CREATE TABLE IF NOT EXISTS agentum_usage (
  identity text PRIMARY KEY, requests bigint NOT NULL, tokens bigint NOT NULL);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	s.db = db
	return s, nil
}
func (s *Store) Close() {
	if s.db != nil {
		s.db.Close()
	}
}
func (s *Store) keys() (map[string]string, error) {
	m := map[string]string{}
	b, err := os.ReadFile(filepath.Join(s.dir, "keys.json"))
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(b, &m); err != nil || m == nil {
		return nil, errors.New("bad gateway key store")
	}
	return m, nil
}

// Change is a local administrative operation. Issuing the same ID rotates it.
func (s *Store) Change(p Principal, revoke bool) (string, error) {
	if !p.valid() {
		return "", errors.New("specify group, kind (client/node) and ID using letters, numbers, . _ -")
	}
	token := "ag_" + p.Kind + "_" + mesh.ID() + mesh.ID()
	if revoke {
		token = ""
	}
	if s.db != nil {
		var err error
		if revoke {
			_, err = s.db.Exec("DELETE FROM agentum_keys WHERE identity=$1", p.key())
		} else {
			_, err = s.db.Exec("INSERT INTO agentum_keys VALUES($1,$2) ON CONFLICT(identity) DO UPDATE SET digest=$2", p.key(), hash(token))
		}
		return token, err
	}
	unlock, err := s.lockKeys(context.Background(), true)
	if err != nil {
		return "", err
	}
	defer unlock()
	m, err := s.keys()
	if err != nil {
		return "", err
	}
	if revoke {
		delete(m, p.key())
	} else {
		m[p.key()] = hash(token)
	}
	if err := s.write("keys.json", m); err != nil {
		return "", err
	}
	return token, nil
}

// Keep the lock on a stable sibling. The keys file itself is replaced by
// rename and must have no open readers on Windows, including in the CLI.
func (s *Store) lockKeys(ctx context.Context, write bool) (func(), error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	lock := flock.New(filepath.Join(s.dir, ".keys.lock"))
	try := lock.TryRLockContext
	if write {
		try = lock.TryLockContext
	}
	ok, err := try(ctx, 5*time.Millisecond)
	if err != nil || !ok {
		lock.Close()
		if err == nil {
			err = errors.New("key store busy")
		}
		return nil, err
	}
	return func() { _ = lock.Close() }, nil
}
func (s *Store) write(name string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	path := filepath.Join(s.dir, name)
	file, err := os.CreateTemp(s.dir, ".update-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	e := file.Close()
	if err != nil {
		return err
	}
	if e != nil {
		return e
	}
	return os.Rename(file.Name(), path)
}
func (s *Store) lookup(ctx context.Context, digest string) (Principal, bool) {
	var id string
	if s.db != nil {
		if s.db.QueryRowContext(ctx, "SELECT identity FROM agentum_keys WHERE digest=$1", digest).Scan(&id) != nil {
			return Principal{}, false
		}
	} else {
		unlock, err := s.lockKeys(ctx, false)
		if err != nil {
			return Principal{}, false
		}
		m, err := s.keys()
		unlock()
		if err != nil {
			return Principal{}, false
		}
		for name, d := range m {
			if d == digest {
				id = name
				break
			}
		}
	}
	a := strings.Split(id, "/")
	if len(a) != 3 {
		return Principal{}, false
	}
	p := Principal{a[0], a[1], a[2]}
	return p, p.valid()
}

type Stats struct{ Requests, Tokens int64 }

func (s *Store) stats(p Principal, add *Stats) (Stats, error) {
	var v Stats
	if s.db != nil {
		if add != nil {
			_, err := s.db.Exec(`INSERT INTO agentum_usage VALUES($1,$2,$3) ON CONFLICT(identity)
    DO UPDATE SET requests=agentum_usage.requests+$2,tokens=agentum_usage.tokens+$3`, p.key(), add.Requests, add.Tokens)
			return v, err
		}
		err := s.db.QueryRow("SELECT requests,tokens FROM agentum_usage WHERE identity=$1", p.key()).Scan(&v.Requests, &v.Tokens)
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		return v, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	path := fmt.Sprintf("%s.%s.json", p.Kind, hash(p.key()))
	b, err := os.ReadFile(filepath.Join(s.dir, path))
	if err == nil {
		if err = json.Unmarshal(b, &v); err != nil {
			return v, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return v, err
	}
	if add != nil {
		v.Requests += add.Requests
		v.Tokens += add.Tokens
		return v, s.write(path, v)
	}
	return v, nil
}
