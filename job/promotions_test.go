package job

import (
	"context"
	"encoding/hex"
	"errors"
	"io/fs"
	"testing"

	"github.com/jackc/pgx/v5"
	"grail/internal/testdb"
	"grail/migrate"
	"grail/record"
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
	handler := func(context.Context, pgx.Tx, int64, int) error { return nil }
	selected, err := Select(db, []string{string(a)}, Runner[int]{Queue: a}.HandleTx(handler))
	check(t, err)
	for name, work := range map[string]Poll{
		"tx": func(ctx context.Context) (bool, error) { return a.WorkOneTx(ctx, db, handler) },
		"external": func(ctx context.Context) (bool, error) {
			return a.PerformOne(ctx, db, func(context.Context, int64, int) error { return nil })
		},
		"selected": selected,
	} {
		t.Run(name, func(t *testing.T) {
			ctx, events := captureEvents(t)
			check(t, record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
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
			_, err = b.Admin().ClearReady(ctx, db)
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
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueAllWith(ctx, tx, []int{1, 2, 3}, opts) }))
	clear := func(tx pgx.Tx) error {
		n, err := q.Admin().ClearReady(ctx, tx)
		if n != 1 || err != nil {
			t.Fatal(n, err)
		}
		return nil
	}
	rollback := errors.New("rollback")
	err := record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		check(t, clear(tx))
		return rollback
	})
	if err != rollback || len(releases(*events)) != 0 {
		t.Fatal(err, *events)
	}
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		check(t, clear(tx))
		return rollback
	})
	if got := releases(*events); err != rollback || len(got) != 1 || !got[0].InTransaction {
		t.Fatal(err, *events)
	}
	*events = nil
	check(t, ObservePromotions(ctx, db, func(tx pgx.Tx) error {
		err := ObservePromotions(ctx, tx, func(sp pgx.Tx) error { check(t, clear(sp)); return rollback })
		if err != rollback {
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
	r := migrate.Runner{URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{Migrations()}}
	const q Queue[int] = "email"
	for _, version := range []migrate.Version{21, 22} {
		check(t, r.To(ctx, version))
		check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			return q.EnqueueAllWith(ctx, tx, []int{1, 2}, Options{Concurrency: Concurrency{Key: "one"}})
		}))
		_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET reserved_until=now() WHERE slot IS NOT NULL")
		check(t, err)
		_, err = q.Admin().DispatchNext(ctx, db, 1)
		check(t, err)
		if got := releases(*events); len(got) != int(version-21) {
			t.Fatal(version, *events)
		}
		_, err = db.Exec(ctx, "DELETE FROM grail_jobs.pending")
		check(t, err)
	}
}

func TestPromotionCommitFailure(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "email"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return q.EnqueueAllWith(ctx, tx, []int{1, 2}, Options{Concurrency: Concurrency{Key: "one"}})
	}))
	_, err := db.Exec(ctx, `CREATE FUNCTION reject_release() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'rollback release'; END $$;
 CREATE CONSTRAINT TRIGGER reject_release AFTER UPDATE ON grail_jobs.pending
 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (OLD.blocked AND NOT NEW.blocked)
 EXECUTE FUNCTION reject_release()`)
	check(t, err)
	if n, err := q.Admin().ClearReady(ctx, db); err == nil || n != 0 || len(releases(*events)) != 0 {
		t.Fatal(n, err, *events)
	}
	_, err = db.Exec(ctx, "DROP TRIGGER reject_release ON grail_jobs.pending")
	check(t, err)
	if n, err := q.Admin().ClearReady(ctx, db); err != nil || n != 1 || len(releases(*events)) != 1 {
		t.Fatal(n, err, *events)
	}
}

func TestPromotionExplicitRelease(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "email"
	key := Concurrency{Key: "one"}
	check(t, ObservePromotions(ctx, db, func(tx pgx.Tx) error {
		check(t, q.EnqueueAllWith(ctx, tx, []int{1, 2}, Options{Concurrency: key}))
		_, err := tx.Exec(ctx, "UPDATE grail_jobs.pending SET reserved_until=now() WHERE slot IS NOT NULL")
		check(t, err)
		ok, err := q.Admin().ReleaseBlocked(ctx, tx, key)
		if !ok || err != nil {
			t.Fatal(ok, err)
		}
		return nil
	}))
	if got := releases(*events); len(got) != 1 || !got[0].InTransaction || got[0].JobID != 2 {
		t.Fatal(*events)
	}
}
