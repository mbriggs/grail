package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	engine "github.com/mbriggs/grail/internal/sqlitejob"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

// Handler binds a queue to its payload type, retry policy and execution mode.
type Handler struct {
	err    error
	worker engine.Handler
}

// Handle registers external work with the default retry policy. The handler
// runs outside the writer transaction and may be retried after process
// loss. Use the job ID to deduplicate external effects.
func (q Queue[T]) Handle(fn func(context.Context, int64, T) error) Handler {
	return Runner[T]{Queue: q}.Handle(fn)
}

// HandleTx commits short database effects and acknowledgement in one writer
// transaction. Cancellation while acquiring the writer releases the unused
// attempt after a clean rollback if the lease is still owned and release
// succeeds. Use Handle for network calls.
func (q Queue[T]) HandleTx(fn func(context.Context, *sqlite.Tx, int64, T) error) Handler {
	return Runner[T]{Queue: q}.HandleTx(fn)
}

// Poll validates one handler before the worker starts. Use Select when
// several handlers should compete for a single priority-ordered claim.
// Without schedules or reservations to dispatch, empty and paused queues
// need only a read. Work committed after that read waits for the next poll.
func (h Handler) Poll(db *sql.DB) (job.Poll, error) {
	return Select(db, nil, h)
}

// Handle registers an external handler with the configured retry policy.
func (r Runner[T]) Handle(fn func(context.Context, int64, T) error) Handler {
	if fn == nil {
		return Handler{err: fmt.Errorf("job: invalid handler for %q", r.Queue)}
	}
	return r.bind(false, func(ctx context.Context, _ *sqlite.Tx, id int64, value T) error { return fn(ctx, id, value) })
}

// HandleTx registers a transactional handler with the configured retry policy.
func (r Runner[T]) HandleTx(fn func(context.Context, *sqlite.Tx, int64, T) error) Handler {
	if fn == nil {
		return Handler{err: fmt.Errorf("job: invalid handler for %q", r.Queue)}
	}
	return r.bind(true, fn)
}

func (h Handler) poll(db *sql.DB) job.Poll {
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
		if h.err != nil {
			return nil, h.err
		}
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
