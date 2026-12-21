package job

import (
	"bytes"
	"context"
	"encoding/hex"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func TestReleaseBlocked(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const a Queue[int] = "exports"
	const b Queue[int] = "reports"
	key := Concurrency{Key: "private-account", Group: "shared"}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		check(t, a.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2}, Options{Concurrency: key}))
		return b.EnqueueWith(ctx, pg.WrapTx(tx), 3, Options{Concurrency: key, Priority: -2})
	}))
	_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET reserved_until=now() WHERE slot IS NOT NULL")
	check(t, err)
	observed, events := captureEvents(t)
	for _, want := range []bool{true, false} {
		got, releaseBlockedErr := a.ReleaseBlocked(observed, pg.Wrap(db), key)
		if releaseBlockedErr != nil || got != want {
			t.Fatal(got, releaseBlockedErr)
		}
	}
	checkKinds(t, *events, ReleaseBlocked, ReleaseBlocked)
	promoted, waiting := (*events)[0], (*events)[1]
	if promoted.Queue != string(b) || promoted.JobID != 3 || !promoted.Released || promoted.Duration <= 0 || promoted.ConcurrencyDigest != hex.EncodeToString(key.digest(string(a))) || waiting.JobID != 1 || waiting.Released {
		t.Fatal(*events)
	}
	var buf bytes.Buffer
	LogEvents(slog.New(slog.NewJSONHandler(&buf, nil)))(ctx, promoted)
	if strings.Contains(buf.String(), key.Key) || strings.Contains(buf.String(), promoted.ConcurrencyDigest) || !strings.Contains(buf.String(), `"released":true`) {
		t.Fatal(buf.String())
	}
	leased, err := take(ctx, pg.Wrap(db), string(b), 0)
	check(t, err)
	_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET reserved_until=now() WHERE slot IS NOT NULL")
	check(t, err)
	if n, err := (Dispatcher{BatchSize: 5}).SweepBlocked(observed, pg.Wrap(db)); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	if ok, err := a.ReleaseBlocked(observed, pg.Wrap(db), key); ok || err != nil {
		t.Fatal("stole live lease", ok, err)
	}
	check(t, leased.apply(ctx, pg.Wrap(db), resolution{}))
}

func TestReleaseMissedPromotion(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	records := pg.Open(db)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const q Queue[int] = "reports"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2}, Options{Concurrency: Concurrency{Key: "account"}})
	}))
	// A sweep that finds a live holder must release both locks even when
	// the surrounding transaction remains open.
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var count int
		check(t, tx.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.try_release($1)", Concurrency{Key: "account"}.digest(string(q))).Scan(&count))
		if count != 0 {
			t.Fatal("promoted waiter under a live reservation")
		}
		_, lockErr := db.Exec(ctx, "SELECT * FROM grail_jobs.key_limits FOR UPDATE NOWAIT; SELECT id FROM grail_jobs.pending WHERE blocked FOR UPDATE NOWAIT")
		return lockErr
	}))
	holder, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, holder)
	_, err = holder.Exec(ctx, "SELECT id FROM grail_jobs.pending WHERE blocked FOR UPDATE")
	check(t, err)
	if n, clearReadyErr := q.clearReady(ctx, pg.Wrap(db)); clearReadyErr != nil || n != 1 {
		t.Fatal(n, clearReadyErr)
	}
	if n, sweepBlockedErr := (Dispatcher{BatchSize: 1}).SweepBlocked(ctx, records); sweepBlockedErr != nil || n != 0 {
		t.Fatal(n, sweepBlockedErr)
	}
	check(t, holder.Rollback(ctx))
	stats, err := q.Stats(ctx, records)
	check(t, err)
	if stats.Blocked != 1 || stats.Ready != 0 {
		t.Fatal(stats)
	}
	observed, events := captureEvents(t)
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	if n, sweepBlockedErr := (Dispatcher{BatchSize: 5}).SweepBlocked(observed, pg.Wrap(tx)); n != 1 || sweepBlockedErr != nil {
		t.Fatal(n, sweepBlockedErr)
	}
	check(t, tx.Rollback(ctx))
	checkKinds(t, *events, ReleaseBlocked, ReleaseManyBlocked)
	for _, e := range *events {
		if !e.InTransaction || e.Err != nil {
			t.Fatal(e)
		}
	}
	*events = nil
	poll := ConcurrencyMaintenance(records)
	worked, err := poll(observed)
	if err != nil || !worked {
		t.Fatal(worked, err)
	}
	worked, err = poll(observed)
	if err != nil || worked {
		t.Fatal(worked, err)
	}
	checkKinds(t, *events, ReleaseBlocked, ReleaseManyBlocked)
	stats, err = q.Stats(ctx, records)
	check(t, err)
	if stats.Blocked != 0 || stats.Ready != 1 {
		t.Fatal(stats)
	}
}

func TestReleasePageSkipsContendedKey(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const q Queue[int] = "reports"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		for _, key := range []string{"a", "b", "c"} {
			check(t, q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2, 3, 4}, Options{Concurrency: Concurrency{Key: key, Limit: 2}}))
		}
		return nil
	}))
	_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET reserved_until=now() WHERE slot IS NOT NULL")
	check(t, err)
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	// Both sweepers see the same eligible keys. The second must skip the
	// first key under the row lock and still make progress.
	if n, err := (Dispatcher{BatchSize: 1}).SweepBlocked(ctx, pg.Wrap(tx)); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	observed, events := captureEvents(t)
	if n, err := (Dispatcher{BatchSize: 1}).SweepBlocked(observed, pg.Wrap(db)); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	check(t, tx.Commit(ctx))
	if n, err := (Dispatcher{BatchSize: 5}).SweepBlocked(observed, pg.Wrap(db)); n != 3 || err != nil {
		t.Fatal(n, err)
	}
	if n, err := (Dispatcher{BatchSize: 5}).SweepBlocked(observed, pg.Wrap(db)); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if n, err := (Dispatcher{BatchSize: 5}).SweepBlocked(observed, pg.Wrap(db)); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	checkKinds(t, *events, ReleaseBlocked, ReleaseManyBlocked, ReleaseBlocked, ReleaseBlocked, ReleaseBlocked, ReleaseManyBlocked, ReleaseBlocked, ReleaseManyBlocked, ReleaseManyBlocked)
	for i, n := range map[int]int64{1: 1, 5: 3, 7: 1, 8: 0} {
		e := (*events)[i]
		if e.Affected != n || e.Duration <= 0 || e.InTransaction || e.Err != nil || i > 1 && e.Count != 5 {
			t.Fatal(e)
		}
	}
}

func TestReleaseUpgrade(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	_, err = tx.Exec(ctx, "DROP FUNCTION grail_jobs.try_release(bytea)")
	check(t, err)
	if _, sweepBlockedErr := (Dispatcher{BatchSize: 1}).SweepBlocked(ctx, pg.Wrap(tx)); sweepBlockedErr == nil {
		t.Fatal("missing migration")
	}
	checkKinds(t, *events, ReleaseManyBlocked)
	if (*events)[0].Err == nil || (*events)[0].Affected != 0 {
		t.Fatal(*events)
	}
	check(t, tx.Rollback(ctx))
	const q Queue[int] = "q"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2}, Options{Concurrency: Concurrency{Key: "q"}})
	}))
	upgradeCycle(t, db, nil)
	if n, clearReadyErr := q.clearReady(ctx, pg.Wrap(db)); n != 1 || clearReadyErr != nil {
		t.Fatal(n, clearReadyErr)
	}
	stats, err := q.Stats(ctx, pg.Wrap(db))
	if err != nil || stats.Ready != 1 || stats.Blocked != 0 {
		t.Fatal(stats, err)
	}
}

func TestReleaseInput(t *testing.T) {
	t.Parallel()
	if _, err := (Dispatcher{BatchSize: -1}).SweepBlocked(t.Context(), nil); err == nil {
		t.Fatal("zero limit")
	}
	if _, err := Queue[any]("a").ReleaseBlocked(t.Context(), nil, Concurrency{}); err == nil {
		t.Fatal("empty key")
	}
}

func TestReleaseCommitFailure(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "delivery"
	key := Concurrency{Key: "one"}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2}, Options{Concurrency: key})
	}))
	_, err := db.Exec(ctx, `UPDATE grail_jobs.pending SET reserved_until=now() WHERE slot IS NOT NULL;
 CREATE FUNCTION reject_promotion() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'reject promotion'; END $$;
 CREATE CONSTRAINT TRIGGER reject_promotion AFTER UPDATE ON grail_jobs.pending
 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (OLD.blocked AND NOT NEW.blocked)
 EXECUTE FUNCTION reject_promotion()`)
	check(t, err)
	observed, events := captureEvents(t)
	if n, err := (Dispatcher{BatchSize: 10}).SweepBlocked(observed, pg.Wrap(db)); err == nil || n != 0 {
		t.Fatal(n, err)
	}
	if ok, err := q.ReleaseBlocked(observed, pg.Wrap(db), key); err == nil || ok {
		t.Fatal(ok, err)
	}
	checkKinds(t, *events, ReleaseManyBlocked, ReleaseBlocked)
	for _, e := range *events {
		if e.Err == nil || e.Affected != 0 || e.Released || e.JobID != 0 {
			t.Fatal(e)
		}
	}
	var id int64
	check(t, db.QueryRow(ctx, "SELECT id FROM grail_jobs.pending WHERE blocked").Scan(&id))
	if id != 2 {
		t.Fatal(id)
	}
}

// A scheduled enqueue updates the key without dispatching the waiter.
// SweepBlocked must consult the key and not the waiter's original limit.
func TestReleaseUpdatedCapacity(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "exports"
	opts := Options{Concurrency: Concurrency{Key: "printer", Limit: 1}}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if err := q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2}, opts); err != nil {
			return err
		}
		opts.Concurrency.Limit = 2
		opts.At = time.Now().Add(time.Hour)
		return q.EnqueueWith(ctx, pg.WrapTx(tx), 3, opts)
	}))
	n, err := (Dispatcher{BatchSize: 1}).SweepBlocked(ctx, pg.Wrap(db))
	check(t, err)
	stats, err := q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if n != 1 || stats.Ready != 2 || stats.Blocked != 0 || stats.Scheduled != 1 {
		t.Fatal(n, stats)
	}
}
