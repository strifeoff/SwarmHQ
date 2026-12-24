package foundation

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

// Record is a revisioned aggregate. Each batch commits with its single
// durable event. The caller advances its in-memory state only after commit.
type Record struct {
	Kind, ID string
	Version  int64
	Body     json.RawMessage
}

func (e *Engine) Records(kind string) ([]Record, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.check(); err != nil {
		return nil, err
	}
	return e.repo.readRecords(kind)
}
func (e *Engine) Commit(batch []Record, event Event) error {
	return e.commitBatch(batch, event, nil)
}

// CommitQuote links a user-selected verbatim extract to an immutable report.
// The receipt, publication flag, evidence and board revision are atomic.
func (e *Engine) CommitQuote(batch []Record, event Event, report, section, quote string) error {
	p := Proposal{Section: section, Fact: quote, Evidence: quote}
	if p.validate(report) != nil || event.Actor != "user" || event.Type != "automation.publish" || event.RunID == "" {
		return ErrInvalid
	}
	now := time.Now().UTC()
	run := Run{ID: "report-" + event.RunID, Pipeline: "automation.report.v1", Revision: 1, State: Completed,
		Input: Input{Source: "automation/" + event.RunID, Quote: quote}, Output: &p, Snapshot: hash([]byte(report)), Created: now, Updated: now}
	return e.commitBatch(batch, event, &run)
}
func (e *Engine) commitBatch(batch []Record, event Event, run *Run) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.check(); err != nil {
		return err
	}
	event.At = time.Now().UTC()
	if err := e.repo.writeRecords(batch, event, run); err != nil {
		return err
	}
	e.notify()
	return nil
}
func (l *local) readRecords(kind string) ([]Record, error) {
	rows, err := l.db.Query("SELECT id,version,body FROM records WHERE kind=?", kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Record
	for rows.Next() {
		r := Record{Kind: kind}
		if err = rows.Scan(&r.ID, &r.Version, &r.Body); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
func insertFact(tx *sql.Tx, r *Run) error {
	if err := tx.QueryRow("SELECT COALESCE(MAX(rev),0)+1 FROM board").Scan(&r.BoardRevision); err != nil {
		return err
	}
	f := Fact{Revision: r.BoardRevision, RunID: r.ID, Source: r.Input.Source, Snapshot: r.Snapshot, Proposal: *r.Output, Status: "Documented", Approved: r.Updated}
	blob, err := json.Marshal(f)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO board(rev,run_id,body) VALUES(?,?,?)", r.BoardRevision, r.ID, blob)
	return err
}
func (l *local) writeRecords(batch []Record, event Event, run *Run) error {
	tx, err := l.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, r := range batch {
		if r.ID == "" || r.Kind == "" || r.Version < 1 || !json.Valid(r.Body) {
			return ErrInvalid
		}
		if r.Version == 1 {
			res, err := tx.Exec("INSERT OR IGNORE INTO records VALUES (?,?,?,?)", r.Kind, r.ID, r.Version, []byte(r.Body))
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil || n != 1 {
				return ErrConflict
			}
		} else {
			res, err := tx.Exec("UPDATE records SET version=?,body=? WHERE kind=? AND id=? AND version=?", r.Version, []byte(r.Body), r.Kind, r.ID, r.Version-1)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil || n != 1 {
				return ErrConflict
			}
		}
	}
	if run != nil {
		if _, err = tx.Exec("INSERT INTO runs(id,rev,state,body) VALUES(?,?,?,?)", run.ID, run.Revision, run.State, []byte("{}")); err != nil {
			return err
		}
		if err = insertFact(tx, run); err != nil {
			return err
		}
		body, err := json.Marshal(run)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE runs SET body=? WHERE id=?", body, run.ID); err != nil {
			return err
		}
	}
	if err = appendEvent(context.Background(), tx, event); err != nil {
		return err
	}
	return tx.Commit()
}
