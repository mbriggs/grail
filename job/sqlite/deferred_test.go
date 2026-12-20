package sqlitejob

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestSolidQueueDeferred(t *testing.T) {
	checkDeferred(t, solidQueueAdapter(t, "deferred.rb"))
}

func TestDeferredEnqueue(t *testing.T) {
	checkDeferred(t, `rollback []
inside [1,2]
hook 5
commit [1,2,3,4,5]
reprints 2200000000
hook 9
failure [1,2,3,4,5,6]`)
}

type deferredQueue[T any] struct {
	root       func(func(T) error) error
	nested     func(T, func(T) error) error
	scope      func(T) record.TransactionCallbacks
	bulk       func(context.Context, T, []Entry[int]) error
	priorities func(T) string
	send       func(Entry[int], func(int32) error) error
	schedule   func() string
}

func checkDeferred(t *testing.T, want string) {
	t.Helper()
	t.Run("SQLite", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		db, other := openQueue(t)
		run := func(f func(*sqlite.Tx) error) func(*sqlite.Tx) (int, error) {
			return func(tx *sqlite.Tx) (int, error) { return 0, f(tx) }
		}
		q := deferredQueue[*sqlite.Tx]{
			root: func(f func(*sqlite.Tx) error) error { _, err := sqlite.Transaction(ctx, db, run(f)); return err },
			nested: func(tx *sqlite.Tx, f func(*sqlite.Tx) error) error {
				_, err := sqlite.Transaction(ctx, tx, run(f))
				return err
			},
			scope: func(tx *sqlite.Tx) record.TransactionCallbacks { return sqlite.Callbacks(tx) },
			bulk:  Queue[int]("labels").EnqueueBatch,
			priorities: func(tx *sqlite.Tx) string {
				var rows string
				mustOK(t, tx.QueryRowContext(ctx, "SELECT coalesce(group_concat(priority ORDER BY id),'') FROM grail_jobs_pending").Scan(&rows))
				return rows
			},
			send: func(e Entry[int], hook func(int32) error) error {
				p := Producer[int]{Queue: "reprints", AroundEnqueue: func(ctx context.Context, _ *sqlite.Tx, v *Entry[int], next job.Next) error {
					if err := hook(v.Options.Priority); err != nil {
						return err
					}
					return next(ctx)
				}}
				return p.EnqueueWith(ctx, db, e.Value, e.Options)
			},
			schedule: func() string {
				var queue string
				var at int64
				mustOK(t, other.QueryRowContext(ctx, "SELECT queue, scheduled_at FROM grail_jobs_pending WHERE priority=5").Scan(&queue, &at))
				return fmt.Sprint(queue, " ", time.UnixMilli(at).Unix())
			},
		}
		q.check(t, ctx, want)
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		db := testdb.Postgres(t, job.Migrations())
		q := deferredQueue[pgx.Tx]{
			root:   func(f func(pgx.Tx) error) error { return record.TransactionFunc(ctx, db, f) },
			nested: func(tx pgx.Tx, f func(pgx.Tx) error) error { return record.TransactionFunc(ctx, tx, f) },
			scope:  func(tx pgx.Tx) record.TransactionCallbacks { return record.Callbacks(tx) },
			bulk:   job.Queue[int]("labels").EnqueueBatch,
			priorities: func(tx pgx.Tx) string {
				var rows string
				mustOK(t, tx.QueryRow(ctx, "SELECT coalesce(string_agg(priority::text,',' ORDER BY id),'') FROM grail_jobs.pending").Scan(&rows))
				return rows
			},
			send: func(e Entry[int], hook func(int32) error) error {
				p := job.Producer[int]{Queue: "reprints", AroundEnqueue: func(ctx context.Context, _ pgx.Tx, v *Entry[int], next job.Next) error {
					if err := hook(v.Options.Priority); err != nil {
						return err
					}
					return next(ctx)
				}}
				return p.EnqueueWith(ctx, db, e.Value, e.Options)
			},
			schedule: func() string {
				var queue string
				var at time.Time
				mustOK(t, db.QueryRow(ctx, "SELECT queue, available_at FROM grail_jobs.pending WHERE priority=5").Scan(&queue, &at))
				return fmt.Sprint(queue, " ", at.Unix())
			},
		}
		q.check(t, ctx, want)
	})
}

func (q deferredQueue[T]) check(t *testing.T, ctx context.Context, want string) {
	var trace strings.Builder
	rows := func(stage string) {
		mustOK(t, q.root(func(tx T) error { fmt.Fprintf(&trace, "%s [%s]\n", stage, q.priorities(tx)); return nil }))
	}
	offline, abort := errors.New("offline"), errors.New("rollback")
	var published error
	hook := func(priority int32) error {
		fmt.Fprintln(&trace, "hook", priority)
		if priority == 9 {
			return offline
		}
		return nil
	}
	submit := func(tx T, e Entry[int]) error {
		return q.scope(tx).AfterCommit(func() { published = q.send(e, hook) })
	}
	entry := func(n int32) Entry[int] { return Entry[int]{Value: int(n), Options: Options{Priority: n}} }
	err := q.root(func(tx T) error {
		mustOK(t, q.nested(tx, func(child T) error { return submit(child, entry(7)) }))
		return abort
	})
	if !errtree.Exact(err, abort) {
		t.Fatal(err)
	}
	rows("rollback")
	mustOK(t, q.root(func(tx T) error {
		err := q.nested(tx, func(child T) error {
			mustOK(t, submit(child, entry(8)))
			return abort
		})
		if !errtree.Exact(err, abort) {
			t.Fatal(err)
		}
		mustOK(t, q.bulk(ctx, tx, []Entry[int]{entry(1), entry(2)}))
		mustOK(t, q.scope(tx).AfterCommit(func() {
			mustOK(t, q.root(func(target T) error { return q.bulk(ctx, target, []Entry[int]{entry(3), entry(4)}) }))
		}))
		mustOK(t, q.nested(tx, func(child T) error {
			e := entry(5)
			e.Options.At = time.Unix(2200000000, 0)
			err := submit(child, e)
			e.Options = Options{}
			return err
		}))
		fmt.Fprintf(&trace, "inside [%s]\n", q.priorities(tx))
		return nil
	}))
	mustOK(t, published)
	rows("commit")
	fmt.Fprintln(&trace, q.schedule())
	mustOK(t, q.root(func(tx T) error {
		mustOK(t, q.bulk(ctx, tx, []Entry[int]{entry(6)}))
		return submit(tx, entry(9))
	}))
	if !errtree.Exact(published, offline) {
		t.Fatal(published)
	}
	rows("failure")
	if got := strings.TrimSpace(trace.String()); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}
