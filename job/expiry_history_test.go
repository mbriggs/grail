//go:build !grail_sqlite

package job

import (
	"context"
	"encoding/hex"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

// Each page starts from the same three committed key pairs. Another session
// can prevent a transfer by locking any one of three different rows.
func TestExpiryContention(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	for _, k := range []string{"first", "second", "third"} {
		check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			return Queue[int]("mail").EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2}, Options{Concurrency: Concurrency{Key: k}})
		}))
	}
	_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET reserved_until=now() WHERE slot IS NOT NULL")
	check(t, err)
	rows, err := db.Query(ctx, "SELECT digest FROM grail_jobs.key_limits ORDER BY digest")
	check(t, err)
	keys, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	check(t, err)
	for _, lock := range []struct{ name, query string }{
		{"capacity", "SELECT FROM grail_jobs.key_limits WHERE digest=$1"},
		{"owner", "SELECT FROM grail_jobs.pending WHERE concurrency_key=$1 AND slot IS NOT NULL"},
		{"waiter", "SELECT FROM grail_jobs.pending WHERE concurrency_key=$1 AND blocked"},
	} {
		t.Run(lock.name, func(t *testing.T) {
			locker, err := db.Begin(ctx)
			check(t, err)
			defer testdb.RollbackContext(ctx, t, locker)
			tag, err := locker.Exec(ctx, lock.query+" FOR UPDATE", keys[0])
			check(t, err)
			if tag.RowsAffected() != 1 {
				t.Fatal(tag)
			}
			for _, mode := range []string{"global", "queue", "maintenance"} {
				t.Run(mode, func(t *testing.T) {
					observed, events := observeEvents(t, ctx)
					ctx, cancel := context.WithTimeout(observed, 3*time.Second)
					defer cancel()
					tx, err := db.Begin(ctx)
					check(t, err)
					defer testdb.RollbackContext(ctx, t, tx)
					switch mode {
					case "maintenance":
						n, sweepBlockedErr := (Dispatcher{BatchSize: 1}).SweepBlocked(ctx, pg.Wrap(tx))
						check(t, sweepBlockedErr)
						if n != 1 {
							t.Errorf("promoted %d, want 1", n)
						}
					default:
						var n int
						if mode == "global" {
							n, err = (Dispatcher{BatchSize: 1}).DispatchNext(ctx, pg.Wrap(tx))
						} else {
							n, err = Queue[any]("mail").DispatchNext(ctx, pg.Wrap(tx), 1)
						}
						check(t, err)
						if n != 0 {
							t.Errorf("counted %d scheduled jobs", n)
						}
					}
					var owners []int
					check(t, tx.QueryRow(ctx, "SELECT array_agg(payload::text::int ORDER BY concurrency_key) FROM grail_jobs.pending WHERE slot IS NOT NULL").Scan(&owners))
					if len(owners) != 3 || owners[0] != 1 || owners[1] != 2 || owners[2] != 1 {
						t.Fatalf("owners %v, want [1 2 1]", owners)
					}
					if len(*events) == 0 || (*events)[0].Kind != ReleaseBlocked || !(*events)[0].Released || (*events)[0].ConcurrencyDigest != hex.EncodeToString(keys[1]) {
						t.Fatal(*events)
					}
					// A skipped transfer must not pin its capacity or the next page.
					probe, err := locker.Begin(ctx)
					check(t, err)
					defer testdb.RollbackContext(ctx, t, probe)
					for _, k := range [][]byte{keys[0], keys[2]} {
						_, err = probe.Exec(ctx, "SELECT FROM grail_jobs.key_limits WHERE digest=$1 FOR UPDATE NOWAIT", k)
						check(t, err)
					}
				})
			}
		})
	}
}

func TestExpirySharedCapacity(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	key := Concurrency{Group: "shared", Key: "account", Limit: 3}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		q := Queue[int]("mail")
		check(t, q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2, 3}, Options{Concurrency: key}))
		check(t, q.EnqueueWith(ctx, pg.WrapTx(tx), 4, Options{Concurrency: key, Priority: -1}))
		return Queue[int]("export").EnqueueWith(ctx, pg.WrapTx(tx), 5, Options{Concurrency: key, Priority: -2})
	}))
	// The first owner is executing, the second lost its lease, the third
	// never ran. All three original ready reservations have expired.
	_, err := db.Exec(ctx, `UPDATE grail_jobs.pending SET reserved_until=now(),
 claim_token=CASE slot WHEN 1 THEN 'live' WHEN 2 THEN 'lost' END,
 available_at=CASE slot WHEN 1 THEN now()+interval '1 hour' ELSE now() END
 WHERE slot IS NOT NULL`)
	check(t, err)
	for _, step := range []struct {
		queue Queue[any]
		want  string
	}{
		{"idle", "1:live,2:lost,3:"},
		{"mail", "1:live,5:,3:"},
		{"mail", "1:live,5:,4:"},
		{"mail", "1:live,5:,4:"},
	} {
		n, err := step.queue.DispatchNext(ctx, pg.Wrap(db), 10)
		check(t, err)
		var got string
		check(t, db.QueryRow(ctx, `SELECT string_agg(payload::text||':'||coalesce(claim_token,''),',' ORDER BY slot)
 FROM grail_jobs.pending WHERE slot IS NOT NULL`).Scan(&got))
		if n != 0 || got != step.want {
			t.Fatalf("dispatch %s scheduled %d, owners %q, want %q", step.queue, n, got, step.want)
		}
	}
}

func TestExpiryAfterCapacityDrop(t *testing.T) {
	for _, expireBefore := range []bool{true, false} {
		t.Run(map[bool]string{true: "on enqueue", false: "on sweep"}[expireBefore], func(t *testing.T) {
			ctx := t.Context()
			db := testdb.Postgres(t, Migrations())
			q := Queue[int]("mail")
			check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
				return q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2, 3}, Options{Concurrency: Concurrency{Key: "account", Limit: 3}})
			}))
			expire := func() {
				_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET reserved_until=now() WHERE slot IN (2,3)")
				check(t, err)
			}
			if expireBefore {
				expire()
			}
			check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
				return q.EnqueueWith(ctx, pg.WrapTx(tx), 4, Options{Concurrency: Concurrency{Key: "account", Limit: 1}})
			}))
			if !expireBefore {
				expire()
				_, err := (Dispatcher{BatchSize: 1}).DispatchNext(ctx, pg.Wrap(db))
				check(t, err)
			}
			var owners []int
			check(t, db.QueryRow(ctx, "SELECT array_agg(slot) FROM grail_jobs.pending WHERE slot IS NOT NULL").Scan(&owners))
			if len(owners) != 1 || owners[0] != 1 {
				t.Fatal(owners)
			}
		})
	}
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	q := Queue[int]("mail")
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		check(t, q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2, 3}, Options{Concurrency: Concurrency{Key: "account", Limit: 3}}))
		return q.EnqueueWith(ctx, pg.WrapTx(tx), 4, Options{Concurrency: Concurrency{Key: "account", Limit: 1}, Priority: -1})
	}))
	_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET reserved_until=now() WHERE slot IS NOT NULL")
	check(t, err)
	for range 3 {
		_, err = (Dispatcher{BatchSize: 1}).DispatchNext(ctx, pg.Wrap(db))
		check(t, err)
	}
	var owners []int
	check(t, db.QueryRow(ctx, "SELECT array_agg(payload::text::int) FROM grail_jobs.pending WHERE slot IS NOT NULL").Scan(&owners))
	if len(owners) != 1 || owners[0] != 4 {
		t.Fatal(owners)
	}
}
