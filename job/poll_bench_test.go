//go:build !grail_sqlite

package job

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

// Count client statements including transaction control. A PL/pgSQL call
// counts once regardless of how many queries it executes on the server.
type pollStatements struct{ atomic.Int64 }

func (s *pollStatements) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	s.Add(1)
	return ctx
}

func (*pollStatements) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (s *pollStatements) TraceCopyFromStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceCopyFromStartData) context.Context {
	s.Add(1)
	return ctx
}

func (*pollStatements) TraceCopyFromEnd(context.Context, *pgx.Conn, pgx.TraceCopyFromEndData) {}

func BenchmarkIdlePoll(b *testing.B) {
	db := testdb.Postgres(b, Migrations())
	const q Queue[int] = "mail"
	for _, state := range []string{"empty", "scheduled"} {
		b.Run(state, func(b *testing.B) {
			if state == "scheduled" {
				_, err := db.Exec(b.Context(), `
 INSERT INTO grail_jobs.pending(queue,payload,available_at)
 SELECT 'mail','1',now()+interval '1 day' FROM generate_series(1,20000);
 ANALYZE grail_jobs.pending`)
				if err != nil {
					b.Fatal(err)
				}
			}
			for _, mode := range []string{"plain", "observed"} {
				b.Run(mode, func(b *testing.B) {
					ctx := b.Context()
					if mode == "observed" {
						ctx = WithObserver(ctx, func(context.Context, Event) {})
					}
					cfg := db.Config()
					var count pollStatements
					cfg.ConnConfig.Tracer = &count
					pool, err := pgxpool.NewWithConfig(ctx, cfg)
					if err != nil {
						b.Fatal(err)
					}
					defer pool.Close()
					poll := func() {
						worked, err := pollOne(ctx, pool, q.Handle(func(context.Context, int64, int) error {
							b.Error("executed a future job")
							return nil
						}))
						if err != nil || worked {
							b.Fatal(worked, err)
						}
					}
					for range 10 {
						poll()
					}
					count.Store(0)
					b.ReportAllocs()
					for b.Loop() {
						poll()
					}
					b.ReportMetric(float64(count.Load())/float64(b.N), "statements/op")
				})
			}
		})
	}
}

func TestJobStatementBudgets(t *testing.T) {
	db := testdb.Postgres(t, Migrations())
	cfg := db.Config()
	var count pollStatements
	cfg.ConnConfig.Tracer = &count
	ctx, err := WithEnvironment(t.Context(), Environment{Locale: "fr"})
	check(t, err)
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	check(t, err)
	defer pool.Close()
	check(t, pool.Ping(ctx))
	budget := func(op string, limit int64) {
		t.Helper()
		if n := count.Swap(0); n > limit {
			t.Errorf("%s used %d statements, budget %d", op, n, limit)
		}
	}

	const q Queue[int] = "mail"
	cb, err := Callback(Queue[BatchNotification[string]]("done"), "notify", Options{})
	check(t, err)
	cb.RequireProducer = true
	count.Store(0)
	_, err = StartBatch(ctx, pg.Wrap(pool), BatchOptions{OnFinish: cb}, func(tx record.Tx, id BatchID) error {
		return q.EnqueueWith(ctx, tx, 1, Options{Batch: id})
	})
	check(t, err)
	budget("start batch", 5) // BEGIN, batch, member, start, COMMIT

	ctx = WithObserver(ctx, func(context.Context, Event) {})
	worked, err := pollOne(ctx, pool, q.Handle(func(context.Context, int64, int) error { return nil }))
	check(t, err)
	if !worked {
		t.Fatal("missed batch member")
	}
	budget("observed member", 14)
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), 2) }))
	n, err := Queue[any](q).clearReady(ctx, pool)
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	budget("observed clear", 5)
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), 3) }))
	n, err = Queue[any](q).ClearReadyInBatches(ctx, pg.Wrap(pool), 1)
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	budget("observed paged clear", 6)
}
