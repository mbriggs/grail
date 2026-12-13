package job

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Handler binds one queue to its decoder, execution mode and retry rules.
type Handler struct {
	name     string
	batch    int
	err      error
	tx       func(*attemptResult, pgx.Tx, claim) error
	external func(context.Context, *pgxpool.Pool, claim) error
}

func (r Runner[T]) handler() Handler {
	size := r.DispatchBatchSize
	if size == 0 {
		size = DefaultBatchSize
	}
	return Handler{name: string(r.Queue), batch: size, err: r.validate()}
}

// HandleTx registers short database work with WorkOneTx semantics.
func (r Runner[T]) HandleTx(fn func(context.Context, pgx.Tx, int64, T) error) Handler {
	h := r.handler()
	if fn != nil {
		h.tx = func(a *attemptResult, tx pgx.Tx, c claim) error {
			return r.executeTx(a, tx, c, fn)
		}
	}
	return h
}

// Handle registers external work with PerformOne semantics.
func (r Runner[T]) Handle(fn func(context.Context, int64, T) error) Handler {
	h := r.handler()
	if fn != nil {
		h.external = func(ctx context.Context, pool *pgxpool.Pool, c claim) error { return r.execute(ctx, pool, c, fn) }
	}
	return h
}

type selection struct {
	names    []string
	sizes    []int
	global   bool
	handlers map[string]Handler
}

func selectQueues(patterns []string, handlers []Handler) (selection, error) {
	s := selection{global: len(patterns) == 0, handlers: make(map[string]Handler)}
	var names []string
	for _, h := range handlers {
		if h.err != nil {
			return selection{}, h.err
		}
		if h.name == "" || strings.TrimSpace(h.name) != h.name || strings.ContainsAny(h.name, "*\x00") || !utf8.ValidString(h.name) || h.tx == nil && h.external == nil {
			return selection{}, fmt.Errorf("job: invalid handler for %q", h.name)
		}
		if _, ok := s.handlers[h.name]; ok {
			return selection{}, fmt.Errorf("job: duplicate handler for %q", h.name)
		}
		s.handlers[h.name] = h
		names = append(names, h.name)
	}
	slices.Sort(names)
	seen := make(map[string]bool)
	for _, raw := range patterns {
		p := strings.TrimSpace(raw)
		if p == "*" {
			s.global = true
			continue
		}
		prefix, partial := strings.CutSuffix(p, "*")
		if p == "" || strings.Contains(prefix, "*") {
			return selection{}, fmt.Errorf("job: invalid pattern %q", raw)
		}
		matched := false
		for _, name := range names {
			if name != prefix && (!partial || !strings.HasPrefix(name, prefix)) {
				continue
			}
			matched = true
			if seen[name] {
				continue
			}
			s.names = append(s.names, name)
			seen[name] = true
		}
		if !matched {
			return selection{}, fmt.Errorf("job: no registered queue matches %q", raw)
		}
	}
	if s.global {
		s.names = names
	}
	if len(s.names) == 0 {
		return selection{}, errors.New("job: no registered queues")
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
		defer attempt.unwind()
		for {
			c := claim{token: rand.Text()}
			var name string
			var h Handler

			err := ObservePromotions(ctx, pool, func(tx pgx.Tx) error {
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
					attempt = beginAttempt(ctx, name, c)
					return h.tx(&attempt, tx, c)
				}
				if h.external == nil {
					return fmt.Errorf("job: unexpected queue %q", name)
				}
				return nil
			})
			if err != nil {
				if attempt.ctx == nil {
					if name == "" && len(s.names) == 1 {
						name = s.names[0]
					}
					report(name, claim{}, false, err)
				}
				return false, attempt.finish(err)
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
			return true, attempt.finish(nil)
		}
	}, nil
}
