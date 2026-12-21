//go:build !grail_sqlite

package job

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"reflect"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record/pg"
)

// Handler binds one queue to its decoder, execution mode and retry rules.
type Handler struct {
	err      error
	tx       func(context.Context, *attemptResult, pgx.Tx, claim) error
	external func(context.Context, *pgxpool.Pool, claim) error
	name     string
	batch    int
}

// Handle registers external work with the default retry policy.
func (q Queue[T]) Handle(fn func(context.Context, int64, T) error) Handler {
	return Runner[T]{Queue: q}.Handle(fn)
}

// HandleTx registers short database work committed with its acknowledgement.
func (q Queue[T]) HandleTx(fn func(context.Context, pgx.Tx, int64, T) error) Handler {
	return Runner[T]{Queue: q}.HandleTx(fn)
}

func missingDatabase(db any) bool {
	v := reflect.ValueOf(db)
	return !v.IsValid() || (v.Kind() == reflect.Pointer && v.IsNil())
}

// Poll validates one handler before the worker starts. Use Select when
// several handlers should compete for a single priority-ordered claim.
// Transactional handlers accept a connection, pool or transaction. External
// handlers need a pool so they can release the connection while running.
func (h Handler) Poll(db pg.DB) (Poll, error) {
	if h.err != nil {
		return nil, h.err
	}
	if missingDatabase(db) {
		return nil, errors.New("job: missing worker database")
	}
	if h.tx != nil {
		return func(ctx context.Context) (bool, error) { return h.pollTx(ctx, db) }, nil
	}
	if h.external == nil {
		return nil, fmt.Errorf("job: invalid handler for %q", h.name)
	}
	pool, ok := db.(*pgxpool.Pool)
	if !ok {
		return nil, errors.New("job: external handler requires a pool")
	}
	return func(ctx context.Context) (bool, error) { return h.pollExternal(ctx, pool) }, nil
}

func (r Runner[T]) handler() Handler {
	size := r.DispatchBatchSize
	if size == 0 {
		size = DefaultBatchSize
	}
	return Handler{name: string(r.Queue), batch: size, err: r.validate()}
}

// HandleTx registers short database work that commits with its acknowledgement.
func (r Runner[T]) HandleTx(fn func(context.Context, pgx.Tx, int64, T) error) Handler {
	h := r.handler()
	if fn != nil {
		h.tx = func(ctx context.Context, a *attemptResult, tx pgx.Tx, c claim) error {
			return r.executeTx(ctx, a, tx, c, fn)
		}
	}
	return h
}

// Handle registers external work with at-least-once delivery.
func (r Runner[T]) Handle(fn func(context.Context, int64, T) error) Handler {
	h := r.handler()
	if fn != nil {
		h.external = func(ctx context.Context, pool *pgxpool.Pool, c claim) error { return r.execute(ctx, pool, c, fn) }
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
func Select(pool *pgxpool.Pool, patterns []string, handlers ...Handler) (Poll, error) {
	s, err := selectQueues(patterns, handlers)
	if err != nil {
		return nil, err
	}
	if pool == nil {
		return nil, errors.New("job: missing worker pool")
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

			err := observePromotions(ctx, pool, func(tx pgx.Tx) error {
				err := c.poll(ctx, tx, "grail_jobs.poll_selected($1,$2,$3,$4,$5)", []any{s.names, s.sizes, s.global, c.token, lease}, &name)
				if errors.Is(err, pgx.ErrNoRows) {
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
					report(name, c, true, nil)
					work, attempt = beginAttempt(ctx, name, c) //nolint:fatcontext // Each attempt derives from the original caller context.
					return h.tx(work, &attempt, tx, c)
				}
				if h.external == nil {
					return fmt.Errorf("job: unexpected queue %q", name)
				}
				return nil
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
