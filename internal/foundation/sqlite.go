package foundation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
	_ "modernc.org/sqlite"
)

// A storage adapter owns atomic transitions. No SQL crosses this boundary.
type repository interface {
	readRecords(string) ([]Record, error)
	writeRecords([]Record, Event, *Run) error
	load(string) (Run, error)
	replay(Command) (Run, bool, error)
	commit(*Run, string, string, *Command) error
	audit(string, string) error
	list(bool) ([]Run, error)
	events(int64) ([]Event, error)
	cursor() (int64, error)
	board(int64) ([]Fact, error)
	close() error
}
type local struct {
	db   *sql.DB
	lock *flock.Flock
}

const migration1 = `
CREATE TABLE runs(id TEXT PRIMARY KEY, rev INTEGER NOT NULL, state TEXT NOT NULL, body BLOB NOT NULL);
CREATE INDEX run_state ON runs(state);
CREATE TABLE commands(key TEXT PRIMARY KEY, fingerprint TEXT NOT NULL, response BLOB NOT NULL);
CREATE TABLE events(seq INTEGER PRIMARY KEY AUTOINCREMENT, body BLOB NOT NULL);
CREATE TABLE board(rev INTEGER PRIMARY KEY, run_id TEXT UNIQUE NOT NULL REFERENCES runs(id), body BLOB NOT NULL);
PRAGMA user_version=1;`

func openLocal(dir string) (*local, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	lock := flock.New(filepath.Join(dir, "coordinator.lock"))
	ok, err := lock.TryLock()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrBusy
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "foundation.db"))
	if err != nil {
		lock.Close()
		return nil, err
	}
	l := &local{db: db, lock: lock}
	db.SetMaxOpenConns(1)
	if err = l.migrate(); err != nil {
		l.close()
		return nil, err
	}
	return l, nil
}
func (l *local) migrate() error {
	if _, err := l.db.Exec("PRAGMA foreign_keys=ON; PRAGMA synchronous=FULL; PRAGMA busy_timeout=3000"); err != nil {
		return err
	}
	tx, err := l.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err = tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	switch version {
	case 0:
		if _, err = tx.Exec(migration1); err != nil {
			return err
		}
	case 1:
	case 2:
	default:
		return fmt.Errorf("unsupported foundation schema %d", version)
	}
	if version < 2 {
		if _, err = tx.Exec(`CREATE TABLE records(kind TEXT NOT NULL,id TEXT NOT NULL,version INTEGER NOT NULL,body BLOB NOT NULL,PRIMARY KEY(kind,id));
PRAGMA user_version=2;`); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (l *local) close() error { return errors.Join(l.db.Close(), l.lock.Close()) }
func (l *local) load(id string) (Run, error) {
	var r Run
	var body []byte
	err := l.db.QueryRow("SELECT body FROM runs WHERE id=?", id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrMissing
	}
	if err == nil {
		err = json.Unmarshal(body, &r)
	}
	return r, err
}
func (l *local) replay(c Command) (Run, bool, error) {
	var r Run
	var key string
	var body []byte
	err := l.db.QueryRow("SELECT fingerprint,response FROM commands WHERE key=?", c.Key).Scan(&key, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	if key != digest(c) {
		return r, false, ErrConflict
	}
	err = json.Unmarshal(body, &r)
	return r, true, err
}
func appendEvent(ctx context.Context, q interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, ev Event) error {
	body, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, "INSERT INTO events(body) VALUES(?)", body)
	return err
}
func (l *local) audit(id, reason string) error {
	return appendEvent(context.Background(), l.db, Event{RunID: id, Type: "permission.denied", Actor: "user", At: time.Now().UTC(), Reason: reason})
}
func (l *local) commit(r *Run, kind, actor string, c *Command) error {
	tx, err := l.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if r.State == Completed {
		if err = insertFact(tx, r); err != nil {
			return err
		}
	}
	body, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if r.Revision == 1 {
		_, err = tx.Exec("INSERT INTO runs(id,rev,state,body) VALUES(?,?,?,?)", r.ID, r.Revision, r.State, body)
	} else {
		var res sql.Result
		res, err = tx.Exec("UPDATE runs SET rev=?,state=?,body=? WHERE id=? AND rev=?", r.Revision, r.State, body, r.ID, r.Revision-1)
		if err == nil {
			n, e := res.RowsAffected()
			if e != nil {
				return e
			}
			if n != 1 {
				return ErrConflict
			}
		}
	}
	if err != nil {
		return err
	}
	if c != nil {
		if _, err = tx.Exec("INSERT INTO commands(key,fingerprint,response) VALUES(?,?,?)", c.Key, digest(*c), body); err != nil {
			return err
		}
	}
	ev := Event{RunID: r.ID, Revision: r.Revision, Type: kind, Actor: actor, At: r.Updated, Reason: r.Failure}
	if err = appendEvent(context.Background(), tx, ev); err != nil {
		return err
	}
	return tx.Commit()
}

func query[T any](db *sql.DB, sqlText string, args ...any) ([]T, error) {
	rows, err := db.Query(sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []T{}
	for rows.Next() {
		var raw []byte
		var item T
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
func (l *local) list(active bool) ([]Run, error) {
	if active {
		return query[Run](l.db, "SELECT body FROM runs WHERE state=?", Running)
	}
	return query[Run](l.db, "SELECT body FROM runs WHERE state IN ('running','waiting_approval','failed') ORDER BY rowid DESC")
}
func (l *local) board(after int64) ([]Fact, error) {
	return query[Fact](l.db, "SELECT body FROM board WHERE rev>? ORDER BY rev LIMIT 100", after)
}
func (l *local) cursor() (int64, error) {
	var seq int64
	err := l.db.QueryRow("SELECT COALESCE(MAX(seq),0) FROM events").Scan(&seq)
	return seq, err
}
func (l *local) events(after int64) ([]Event, error) {
	rows, err := l.db.Query("SELECT seq,body FROM events WHERE seq>? ORDER BY seq LIMIT 100", after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		var raw []byte
		var seq int64
		if err = rows.Scan(&seq, &raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &e); err != nil {
			return nil, err
		}
		e.Sequence = seq
		out = append(out, e)
	}
	return out, rows.Err()
}
