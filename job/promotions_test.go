package job

import (
	"context"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func releases(events []Event) []Event {
	var result []Event
	for _, e := range events {
		if e.Kind == ReleaseBlocked {
			result = append(result, e)
		}
	}
	return result
}

func TestPromotionWorkers(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	const a Queue[int] = "exports"
	const b Queue[int] = "reports"
	opts := Options{Concurrency: Concurrency{Key: "private", Group: "shared"}}
	handler := func(context.Context, record.Tx, int64, int) error { return nil }
	selected, err := Select(pg.Wrap(db), []string{string(a)}, Runner[int]{Queue: a}.HandleTx(handler))
	check(t, err)
	for name, work := range map[string]Poll{
		"tx": func(ctx context.Context) (bool, error) { return pollOne(ctx, db, a.HandleTx(handler)) },
		"external": func(ctx context.Context) (bool, error) {
			return pollOne(ctx, db, a.Handle(func(context.Context, int64, int) error { return nil }))
		},
		"selected": selected,
	} {
		t.Run(name, func(t *testing.T) {
			ctx, events := captureEvents(t)
			check(t, pg.Wrap(db).Transaction(ctx, func(tx record.Tx) error {
				check(t, a.EnqueueWith(ctx, tx, 1, opts))
				return b.EnqueueWith(ctx, tx, 2, opts)
			}))
			if len(releases(*events)) != 0 {
				t.Fatal(*events)
			}
			var id int64
			check(t, db.QueryRow(ctx, "SELECT id FROM grail_jobs.pending WHERE blocked").Scan(&id))
			worked, err := work(ctx)
			check(t, err)
			got := releases(*events)
			if !worked || len(got) != 1 || got[0].Queue != string(b) || got[0].JobID != id || !got[0].Released || got[0].InTransaction || got[0].ConcurrencyDigest != hex.EncodeToString(opts.Concurrency.digest(string(b))) {
				t.Fatal(worked, *events)
			}
			_, err = b.clearReady(ctx, pg.Wrap(db))
			check(t, err)
		})
	}
}

func TestPromotionTransactions(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "email"
	opts := Options{Concurrency: Concurrency{Key: "one"}}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2, 3}, opts) }))
	clear := func(tx record.Tx) error {
		n, err := q.clearReady(ctx, tx)
		if n != 1 || err != nil {
			t.Fatal(n, err)
		}
		return nil
	}
	rollback := errors.New("rollback")
	err := pg.Wrap(db).Transaction(ctx, func(tx record.Tx) error {
		check(t, clear(tx))
		return rollback
	})
	if !errtree.Exact(err, rollback) || len(releases(*events)) != 0 {
		t.Fatal(err, *events)
	}
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		check(t, clear(pg.WrapTx(tx)))
		return rollback
	})
	if got := releases(*events); !errtree.Exact(err, rollback) || len(got) != 1 || !got[0].InTransaction {
		t.Fatal(err, *events)
	}
	*events = nil
	check(t, observePromotions(ctx, pg.Wrap(db), func(tx record.Tx) error {
		err := observePromotions(ctx, tx, func(sp record.Tx) error { check(t, clear(sp)); return rollback })
		if !errtree.Exact(err, rollback) {
			t.Fatal(err)
		}
		check(t, clear(tx))
		_, err = tx.Exec(ctx, "DELETE FROM grail_jobs.pending WHERE slot IS NOT NULL")
		if len(releases(*events)) != 0 {
			t.Fatal(*events)
		}
		return err
	}))
	got := releases(*events)
	if len(got) != 2 || got[0].JobID != 2 || got[1].JobID != 3 || got[0].InTransaction || got[1].InTransaction {
		t.Fatal(*events)
	}
}

func TestPromotionDispatchUpgrade(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "email"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2}, Options{Concurrency: Concurrency{Key: "one"}})
	}))
	_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET reserved_until=now() WHERE slot IS NOT NULL")
	check(t, err)
	upgradeCycle(t, db, nil)
	_, err = q.DispatchNext(ctx, pg.Wrap(db), 1)
	check(t, err)
	if got := releases(*events); len(got) != 1 {
		t.Fatal(*events)
	}
}

func TestPromotionCommitFailure(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "email"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2}, Options{Concurrency: Concurrency{Key: "one"}})
	}))
	_, err := db.Exec(ctx, `CREATE FUNCTION reject_release() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'rollback release'; END $$;
 CREATE CONSTRAINT TRIGGER reject_release AFTER UPDATE ON grail_jobs.pending
 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (OLD.blocked AND NOT NEW.blocked)
 EXECUTE FUNCTION reject_release()`)
	check(t, err)
	if n, clearReadyErr := q.clearReady(ctx, pg.Wrap(db)); clearReadyErr == nil || n != 0 || len(releases(*events)) != 0 {
		t.Fatal(n, clearReadyErr, *events)
	}
	_, err = db.Exec(ctx, "DROP TRIGGER reject_release ON grail_jobs.pending")
	check(t, err)
	if n, err := q.clearReady(ctx, pg.Wrap(db)); err != nil || n != 1 || len(releases(*events)) != 1 {
		t.Fatal(n, err, *events)
	}
}

func TestPromotionExplicitRelease(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "email"
	key := Concurrency{Key: "one"}
	check(t, observePromotions(ctx, pg.Wrap(db), func(tx record.Tx) error {
		check(t, q.EnqueueAllWith(ctx, tx, []int{1, 2}, Options{Concurrency: key}))
		_, err := tx.Exec(ctx, "UPDATE grail_jobs.pending SET reserved_until=now() WHERE slot IS NOT NULL")
		check(t, err)
		ok, err := q.ReleaseBlocked(ctx, tx, key)
		if !ok || err != nil {
			t.Fatal(ok, err)
		}
		return nil
	}))
	if got := releases(*events); len(got) != 1 || !got[0].InTransaction || got[0].JobID != 2 {
		t.Fatal(*events)
	}
}
