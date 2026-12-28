package job

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"reflect"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
)

// Handler binds one queue to its decoder, execution mode and retry rules.
type Handler struct {
	err      error
	tx       func(context.Context, *attemptResult, record.Tx, claim) error
	external func(context.Context, record.DB, claim) error
	name     string
	batch    int
	// The database passed to Poll or Select picks the engine, so bind both.
	sqlite    sqliteClaimHandler
	sqliteErr error
}

// Queue is the queue that it takes jobs from.
func (h Handler) Queue() string { return h.name }

// Handle registers external work with the default retry policy. The handler
// runs outside any transaction and may run again after process loss. Use the
// job ID to deduplicate external effects.
func (q Queue[T]) Handle(fn func(context.Context, int64, T) error) Handler {
	return Runner[T]{Queue: q}.Handle(fn)
}

// HandleTx registers short database work committed with its acknowledgement.
func (q Queue[T]) HandleTx(fn func(context.Context, record.Tx, int64, T) error) Handler {
	return Runner[T]{Queue: q}.HandleTx(fn)
}

func nilHandle(db any) bool {
	v := reflect.ValueOf(db)
	return !v.IsValid() || (v.Kind() == reflect.Pointer && v.IsNil())
}

// Poll validates one handler before the worker starts. Use Select when
// several handlers should compete for a single priority-ordered claim.
// Transactional handlers accept a connection, pool or transaction. External
// handlers need a pool so they can release the connection while running.
func (h Handler) Poll(db record.DB) (Poll, error) {
	if h.err != nil {
		return nil, h.err
	}
	if isSQLite(db) {
		return sqliteSelect(db, nil, h)
	}
	if checkErr := checkPostgres(db); checkErr != nil {
		return nil, checkErr
	}
	if h.tx != nil {
		return func(ctx context.Context) (bool, error) { return h.pollTx(ctx, db) }, nil
	}
	if h.external == nil {
		return nil, fmt.Errorf("job: invalid handler for %q", h.name)
	}
	if checkPool(db) != nil {
		return nil, errors.New("job: external handler requires a pool")
	}
	return func(ctx context.Context) (bool, error) { return h.pollExternal(ctx, db) }, nil
}

func (r Runner[T]) handler() Handler {
	size := r.DispatchBatchSize
	if size == 0 {
		size = DefaultBatchSize
	}
	return Handler{name: string(r.Queue), batch: size, err: r.validate()}
}

// HandleTx registers short database work that commits with its acknowledgement.
func (r Runner[T]) HandleTx(fn func(context.Context, record.Tx, int64, T) error) Handler {
	h := r.handler()
	if fn != nil {
		h.tx = func(ctx context.Context, a *attemptResult, tx record.Tx, c claim) error {
			return r.executeTx(ctx, a, tx, c, fn)
		}
		h.sqlite, h.sqliteErr = r.sqliteBind(true, fn)
	}
	return h
}

// Handle registers external work with at-least-once delivery.
func (r Runner[T]) Handle(fn func(context.Context, int64, T) error) Handler {
	h := r.handler()
	if fn != nil {
		h.external = func(ctx context.Context, pool record.DB, c claim) error { return r.execute(ctx, pool, c, fn) }
		h.sqlite, h.sqliteErr = r.sqliteBind(false, func(ctx context.Context, _ record.Tx, id int64, value T) error { return fn(ctx, id, value) })
	}
	return h
}

type selection struct {
	handlers map[string]Handler
	names    []string
	sizes    []int
	global   bool
}

func selectQueues(patterns []string, handlers []Handler) (selection, error) {
	s := selection{handlers: make(map[string]Handler)}
	var names []string
	for _, h := range handlers {
		if h.err != nil {
			return selection{}, h.err
		}
		if h.tx == nil && h.external == nil {
			return selection{}, fmt.Errorf("job: invalid handler for %q", h.name)
		}
		s.handlers[h.name] = h
		names = append(names, h.name)
	}
	var err error
	s.names, s.global, err = jobrun.SelectQueues(patterns, names)
	if err != nil {
		return selection{}, err
	}
	for _, name := range s.names {
		s.sizes = append(s.sizes, s.handlers[name].batch)
	}
	return s, nil
}

// Select builds a concurrency-safe poller given concurrency-safe handlers.
// An empty list or "*" selects global priority across registered queues.
// Otherwise queue order wins. Trailing stars expand in lexical order.
// Every pattern must match at least one registered queue.
func Select(pool record.DB, patterns []string, handlers ...Handler) (Poll, error) {
	if isSQLite(pool) {
		return sqliteSelect(pool, patterns, handlers...)
	}
	s, err := selectQueues(patterns, handlers)
	if err != nil {
		return nil, err
	}
	if err := checkPool(pool); err != nil {
		return nil, err
	}
	return func(ctx context.Context) (bool, error) {
		report := observeClaim(ctx)
		var attempt attemptResult
		work := ctx
		defer func() { attempt.unwind(work) }()
		for range jobrun.MaxPages {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			c := claim{token: rand.Text()}
			var name string
			var h Handler

			_, err := limitClaim(ctx, pool, func(claiming context.Context, limit *claimLimit) (struct{}, error) {
				return struct{}{}, observePromotions(claiming, pool, func(tx record.Tx) error {
					limit.begun = true
					err := c.poll(claiming, tx, "grail_jobs.poll_selected($1,$2,$3,$4,$5)", []any{s.names, s.sizes, s.global, c.token, lease}, &name)
					if errors.Is(err, sql.ErrNoRows) {
						return nil
					}
					if err != nil {
						return err
					}
					if c.more {
						return nil
					}

					h = s.handlers[name]
					if h.tx != nil {
						return limit.run(ctx, func() error {
							report(name, c, true, nil)
							work, attempt = beginAttempt(ctx, name, c) //nolint:fatcontext // Each attempt derives from the original caller context.
							attempt.limit = limit
							return h.tx(work, &attempt, tx, c)
						})
					}
					if h.external == nil {
						return fmt.Errorf("job: unexpected queue %q", name)
					}
					return nil
				})
			})
			if err != nil {
				if attempt.start.IsZero() {
					if name == "" && len(s.names) == 1 {
						name = s.names[0]
					}
					report(name, claim{}, false, err)
				}
				return false, attempt.finish(work, err)
			}
			if c.more {
				continue
			}
			if h.tx == nil && h.external == nil {
				return false, nil
			}
			if h.external != nil {
				report(name, c, false, nil)
				return true, h.external(ctx, pool, c)
			}
			return true, attempt.finish(work, nil)
		}
		return false, jobrun.ErrWorkLimit
	}, nil
}
