package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	engine "github.com/mbriggs/grail/internal/sqlitejob"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

// Handler binds a queue to its payload type, retry policy and execution mode.
type Handler struct{ worker engine.Handler }

// Handle registers an external handler with Poll semantics.
func (r Runner[T]) Handle(fn func(context.Context, int64, T) error) Handler {
	if fn == nil {
		return Handler{}
	}
	return r.bind(false, func(ctx context.Context, _ *sqlite.Tx, id int64, value T) error { return fn(ctx, id, value) })
}

// HandleTx registers a transactional handler with PollTx semantics.
func (r Runner[T]) HandleTx(fn func(context.Context, *sqlite.Tx, int64, T) error) Handler {
	if fn == nil {
		return Handler{}
	}
	return r.bind(true, fn)
}

func (h Handler) poll(db *sql.DB) job.Poll {
	if db == nil || h.worker.Run == nil {
		return nil
	}
	return func(ctx context.Context) (bool, error) {
		if observer(ctx) == nil {
			return h.worker.PerformOne(ctx, db)
		}
		start := time.Now()
		worker := h.worker
		worker.Promote = promoter(ctx)
		worked, err := worker.PerformOne(ctx, db)
		if !worked && err != nil {
			claimError(ctx, h.worker.Queue, start, err)
		}
		return worked, err
	}
}

// Select builds a worker poller. An empty list or "*" selects global
// priority across registered queues. Otherwise queue order wins, with
// trailing stars expanded in lexical order. Each pattern must match.
func Select(db *sql.DB, patterns []string, handlers ...Handler) (job.Poll, error) {
	if db == nil {
		return nil, errors.New("sqlitejob: missing worker database")
	}
	names := make([]string, 0, len(handlers))
	byName := make(map[string]Handler, len(handlers))
	for _, h := range handlers {
		if h.worker.Run == nil {
			return nil, engine.ErrSchedule
		}
		names = append(names, h.worker.Queue)
		byName[h.worker.Queue] = h
	}
	names, global, err := jobrun.SelectQueues(patterns, names)
	if err != nil {
		return nil, err
	}
	if len(names) == 1 {
		return byName[names[0]].poll(db), nil
	}
	selector, err := engine.NewSelector(names, global)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) (bool, error) {
		polled := time.Now()
		c, err := selector.Take(ctx, db, promoter(ctx))
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			claimError(ctx, "", polled, err)
			return false, err
		}
		return true, byName[c.Queue].worker.Run(ctx, db, c, polled)
	}, nil
}
