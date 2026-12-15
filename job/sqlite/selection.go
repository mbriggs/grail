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

func (r Runner[T]) engine() engine.Runner {
	return engine.Runner{Queue: string(r.Queue), Attempts: r.Attempts, Wait: r.Wait}
}

// Handle registers an external handler with Poll semantics.
func (r Runner[T]) Handle(fn func(context.Context, int64, T) error) Handler {
	if fn == nil {
		return Handler{}
	}
	return Handler{r.engine().Handle(func(ctx context.Context, id int64, payload []byte) error {
		var value T
		if err := jobrun.Decode(payload, &value); err != nil {
			return err
		}
		return fn(ctx, id, value)
	})}
}

// HandleTx registers a transactional handler with PollTx semantics.
func (r Runner[T]) HandleTx(fn func(context.Context, *sqlite.Tx, int64, T) error) Handler {
	if fn == nil {
		return Handler{}
	}
	return Handler{r.engine().HandleTx(func(ctx context.Context, tx *sqlite.Tx, id int64, payload []byte) error {
		var value T
		if err := jobrun.Decode(payload, &value); err != nil {
			return err
		}
		return fn(ctx, tx, id, value)
	})}
}

func (h Handler) poll(db *sql.DB) job.Poll {
	if db == nil || h.worker.Run == nil {
		return nil
	}
	return func(ctx context.Context) (bool, error) { return h.worker.PerformOne(ctx, db) }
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
		c, name, err := selector.Take(ctx, db)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return true, byName[name].worker.Run(ctx, db, c, polled)
	}, nil
}
