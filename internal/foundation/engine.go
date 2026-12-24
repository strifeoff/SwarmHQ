package foundation

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"agentum/internal/permissions"
	"github.com/google/uuid"
)

type Engine struct {
	mu      sync.Mutex
	repo    repository
	root    string
	project string
	model   Generator
	active  map[string]context.CancelFunc
	wg      sync.WaitGroup
	closed  bool
	fault   error
	changed chan struct{}
}

type Overview struct {
	Project string   `json:"project_id"`
	Models  []string `json:"models"`
	Sources []string `json:"sources"`
	Runs    []Run    `json:"runs"`
	Cursor  int64    `json:"cursor"`
}

func Open(base, workspace, contour string, g Generator) (*Engine, error) {
	if base == "" || workspace == "" {
		return nil, ErrDenied
	}
	root, err := filepath.Abs(workspace)
	if err != nil {
		return nil, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	project := digest([]string{root, contour})
	store, err := openLocal(filepath.Join(base, project))
	if err != nil {
		return nil, err
	}
	e := &Engine{repo: store, root: root, project: project, model: g, active: make(map[string]context.CancelFunc), changed: make(chan struct{})}
	if err = e.recover(); err != nil {
		store.close()
		return nil, err
	}
	return e, nil
}

// Never reissue a generation after a crash. A confirmed proposal has already
// committed in the same transaction as the board revision and command receipt.
func (e *Engine) recover() error {
	runs, err := e.repo.list(true)
	if err != nil {
		return err
	}
	for _, r := range runs {
		if err = e.move(&r, Failed, "interrupted", "recovery", nil); err != nil {
			return err
		}
	}
	return nil
}
func (e *Engine) Close() error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	close(e.changed)
	for _, cancel := range e.active {
		cancel()
	}
	e.mu.Unlock()
	e.wg.Wait()
	return errors.Join(e.fault, e.repo.close())
}
func (e *Engine) check() error {
	if e.closed {
		return ErrBusy
	}
	return e.fault
}
func (e *Engine) ProjectID() string { return e.project }

func (e *Engine) Overview() (Overview, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.check(); err != nil {
		return Overview{}, err
	}
	v := Overview{Project: e.project, Sources: append([]string(nil), sources...), Models: []string{}}
	if e.model != nil {
		v.Models = append(v.Models, e.model.Models()...)
	}
	var err error
	v.Runs, err = e.repo.list(false)
	if err == nil {
		v.Cursor, err = e.repo.cursor()
	}
	return v, err
}
func (e *Engine) Run(id string) (Run, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.check(); err != nil {
		return Run{}, err
	}
	return e.repo.load(id)
}
func (e *Engine) Board(after int64) ([]Fact, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.check(); err != nil {
		return nil, err
	}
	return e.repo.board(after)
}
func (e *Engine) Events(after int64) ([]Event, error) {
	batch, _, err := e.Watch(after)
	return batch, err
}

// Watch captures the wake-up and replay cursor under the same lock. Slow
// consumers never block writers or miss a commit between read and subscribe.
func (e *Engine) Watch(after int64) ([]Event, <-chan struct{}, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.check(); err != nil {
		return nil, nil, err
	}
	batch, err := e.repo.events(after)
	return batch, e.changed, err
}
func (e *Engine) notify() {
	if !e.closed {
		close(e.changed)
		e.changed = make(chan struct{})
	}
}
func (e *Engine) move(r *Run, to State, reason, actor string, c *Command) error {
	kind, err := transition(r, to, reason)
	if err != nil {
		return err
	}
	if err = e.repo.commit(r, kind, actor, c); err != nil {
		return err
	}
	e.notify()
	return nil
}

var keyPattern = regexp.MustCompile(`^[a-zA-Z0-9._-]{8,100}$`)

func (e *Engine) Do(c Command) (Run, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.check(); err != nil {
		return Run{}, err
	}
	if !keyPattern.MatchString(c.Key) {
		return Run{}, ErrInvalid
	}
	if c.Action != Start && !keyPattern.MatchString(c.RunID) {
		return Run{}, ErrInvalid
	}
	if r, found, err := e.repo.replay(c); err != nil || found {
		return r, err
	}
	r, err := e.apply(c)
	if errors.Is(err, ErrDenied) {
		if auditErr := e.repo.audit(c.RunID, string(c.Action)); auditErr != nil {
			return Run{}, auditErr
		}
		e.notify()
	}
	return r, err
}

func (e *Engine) apply(c Command) (Run, error) {
	var r Run
	var err error
	if c.Action == Start {
		if c.RunID != "" || c.Revision != 0 || c.Digest != "" {
			return Run{}, ErrInvalid
		}
		in := c.Input
		in.Quote = strings.ReplaceAll(in.Quote, "\r\n", "\n")
		if in.Manual != nil {
			p := *in.Manual
			in.Manual = &p
		}
		r = Run{ID: uuid.NewString(), Pipeline: Pipeline, Input: in, Created: time.Now().UTC()}
	} else {
		r, err = e.repo.load(c.RunID)
		if err != nil {
			return Run{}, err
		}
		if r.Revision != c.Revision || r.Pipeline != Pipeline {
			return Run{}, ErrConflict
		}
	}
	switch c.Action {
	case Start, Retry:
		if c.Action == Retry && r.State != Failed {
			return Run{}, ErrConflict
		}
		if len(e.active) >= 2 {
			return Run{}, ErrBusy
		}
		if err = knowledgeAccess(e.model, r, permissions.ReadEvidence, false); err != nil {
			return Run{}, err
		}
		if err = evaluate(e.model, r.Input); err != nil {
			return Run{}, err
		}
		snapshot, err := readSource(e.root, r.Input)
		if err != nil {
			return Run{}, err
		}
		if c.Action == Retry && snapshot != r.Snapshot {
			return Run{}, ErrSource
		}
		r.Snapshot = snapshot
		if err = e.move(&r, Running, "", "user", &c); err != nil {
			return Run{}, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), stages[Running].timeout)
		e.active[r.ID] = cancel
		e.wg.Go(func() { defer cancel(); e.finish(ctx, r) })
	case Cancel:
		if err = e.move(&r, Cancelled, "", "user", &c); err != nil {
			return Run{}, err
		}
		if cancel := e.active[r.ID]; cancel != nil {
			cancel()
		}
	case Approve, Reject:
		if r.State != Waiting || r.Digest != c.Digest || r.Digest != r.approvalHash() {
			return Run{}, ErrConflict
		}
		to := Rejected
		if c.Action == Approve {
			if err = knowledgeAccess(e.model, r, permissions.ApplyKnowledge, true); err != nil {
				return Run{}, err
			}
			if err = knowledgeAccess(e.model, r, permissions.ReadEvidence, true); err != nil {
				return Run{}, err
			}
			if r.Output == nil || r.Output.validate(r.Input.Quote) != nil {
				return Run{}, ErrInvalid
			}
			if snapshot, err := readSource(e.root, r.Input); err != nil || snapshot != r.Snapshot {
				return Run{}, ErrSource
			}
			to = Completed
		}
		if err = e.move(&r, to, "", "user", &c); err != nil {
			return Run{}, err
		}
	default:
		return Run{}, ErrInvalid
	}
	return r, nil
}

func (e *Engine) finish(ctx context.Context, r Run) {
	var output *Proposal
	var failure string
	if r.Input.Manual == nil && knowledgeAccess(e.model, r, permissions.GenerateDraft, false) != nil {
		failure = "permission_denied"
	} else {
		output, failure = execute(ctx, e.model, r.Input)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	defer delete(e.active, r.ID)
	current, err := e.repo.load(r.ID)
	if err != nil {
		e.fault = err
		e.notify()
		return
	}
	// Cancellation or a later attempt wins over any late model reply.
	if current.Revision != r.Revision || current.State != Running {
		return
	}
	if e.closed {
		failure = "interrupted"
	} else if ctx.Err() != nil {
		failure = "timeout"
	}
	to := Failed
	if failure == "" {
		r.Output = output
		to = Waiting
	}
	if err = e.move(&r, to, failure, "controller", nil); err != nil {
		e.fault = err
		e.notify()
	}
}
