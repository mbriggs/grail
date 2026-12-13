package job

import (
	"context"
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"grail/internal/testdb"
	"grail/migrate"
)

func TestBulkScheduleLockBudget(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "deliveries"
	at := time.Now().Add(time.Hour)
	// Use a modest page in the shared test cluster. Check the actual lock
	// count so a regression fails without exhausting server-wide lock memory.
	const count = 1000
	batch, err := StartBatch(ctx, db, BatchOptions{}, func(tx pgx.Tx, id BatchID) error {
		entries := make([]Entry[int], count)
		for i := range entries {
			entries[i] = Entry[int]{Value: i, Options: Options{Batch: id, At: at, Concurrency: Concurrency{Key: fmt.Sprint(i)}}}
		}
		if err := q.EnqueueBatch(ctx, tx, entries); err != nil {
			return err
		}
		var locks int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM pg_locks WHERE pid=pg_backend_pid() AND locktype='advisory'").Scan(&locks); err != nil {
			return err
		}
		if locks != 0 {
			t.Errorf("future jobs held %d advisory locks", locks)
		}
		return nil
	})
	check(t, err)
	status, err := batch.Status(ctx, db)
	check(t, err)
	if status.Pending != count {
		t.Fatal(status)
	}
	_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
	check(t, err)
	d := Dispatcher{BatchSize: 10}
	n, err := d.DispatchNext(ctx, db)
	check(t, err)
	if n != 10 {
		t.Fatal(n)
	}
	_, err = db.Exec(ctx, "DELETE FROM grail_jobs.pending")
	check(t, err)
	var keys int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.key_limits").Scan(&keys))
	if keys != 0 {
		t.Fatal(keys)
	}
	status, err = batch.Status(ctx, db)
	check(t, err)
	if status.Pending != 0 || status.Completed != count {
		t.Fatal(status)
	}
}

func TestScheduledLimitLifetime(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	m := migrate.Runner{URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{Migrations()}}
	check(t, m.To(ctx, 19))
	const q Queue[int] = "exports"
	add := func(limit int32) error {
		return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			return q.EnqueueWith(ctx, tx, 1, Options{At: time.Now().Add(time.Hour), Concurrency: Concurrency{Key: "one", Limit: limit}})
		})
	}
	check(t, add(2))
	check(t, m.Migrate(ctx))
	check(t, add(2))
	_, err := db.Exec(ctx, "DELETE FROM grail_jobs.pending WHERE id=(SELECT min(id) FROM grail_jobs.pending)")
	check(t, err)
	if err := add(1); err == nil || !strings.Contains(err.Error(), "Inconsistent concurrency limits") {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, "DELETE FROM grail_jobs.pending")
	check(t, err)
	check(t, add(1))
	check(t, m.To(ctx, 19))
	if err := add(2); err == nil {
		t.Fatal("downgrade dropped capacity checks")
	}
}

func TestConcurrentScheduledLimits(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const q Queue[int] = "requests"
	opts := Options{At: time.Now().Add(time.Hour), Concurrency: Concurrency{Key: "same", Limit: 1}}
	tx, err := db.Begin(ctx)
	check(t, err)
	defer tx.Rollback(context.Background())
	check(t, q.EnqueueWith(ctx, tx, 1, opts))
	other, err := db.Begin(ctx)
	check(t, err)
	defer other.Rollback(context.Background())
	opts.Concurrency.Limit = 2
	pid := other.Conn().PgConn().PID()
	done := make(chan error, 1)
	go func() { done <- q.EnqueueWith(ctx, other, 2, opts) }()
	for {
		var blocked bool
		check(t, db.QueryRow(ctx, "SELECT cardinality(pg_blocking_pids($1))>0", int32(pid)).Scan(&blocked))
		if blocked {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("insert returned before competing commit: %v", err)
		case <-time.After(time.Millisecond):
		}
	}
	check(t, tx.Commit(ctx))
	if err := <-done; err == nil || !strings.Contains(err.Error(), "Inconsistent concurrency limits") {
		t.Fatal(err)
	}
}
