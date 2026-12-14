package job

import (
	"context"
	"errors"
	"io/fs"
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"grail/internal/testdb"
	"grail/migrate"
)

// Start with a genuinely fresh database in both cases. Rolling back the
// current schema would let a leftover function mask an install dependency.
func TestQueueInstall(t *testing.T) {
	for _, path := range []string{"fresh", "upgrade"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			db := testdb.Postgres(t)
			r := migrate.Runner{URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{Migrations()}}
			const q Queue[string] = "welcome"
			if path == "upgrade" {
				check(t, r.To(ctx, 1))
				// Migration 1 predates priority and the current Go enqueue statement.
				_, err := db.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload) VALUES ('welcome','"first"')`)
				check(t, err)
				checkLockedUpgrade(t, db, r)
			}
			check(t, r.Migrate(ctx))
			if path == "fresh" {
				check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, tx, "first") }))
			}
			check(t, r.Migrate(ctx))
			check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, tx, "second") }))
			for _, want := range []string{"first", "second", ""} {
				calls := 0
				worked, err := q.WorkOneTx(ctx, db, func(_ context.Context, _ pgx.Tx, _ int64, body string) error {
					calls++
					if body != want {
						t.Errorf("got %q, want %q", body, want)
					}
					return nil
				})
				if err != nil || worked != (want != "") || calls > 1 || (calls == 1) != worked {
					t.Fatalf("want %q, worked %v, calls %d: %v", want, worked, calls, err)
				}
			}
		})
	}
}

func checkLockedUpgrade(t *testing.T, db *pgxpool.Pool, r migrate.Runner) {
	t.Helper()
	ctx := t.Context()
	tx, err := db.Begin(ctx)
	check(t, err)
	defer tx.Rollback(context.Background())
	_, err = tx.Exec(ctx, "SELECT id FROM grail_jobs.pending FOR UPDATE")
	check(t, err)
	locked := r
	u, err := url.Parse(r.URL)
	check(t, err)
	opts := u.Query()
	opts.Set("lock_timeout", "100ms")
	u.RawQuery = opts.Encode()
	locked.URL = u.String()
	var pg *pgconn.PgError
	if err := locked.Migrate(ctx); !errors.As(err, &pg) || pg.Code != "55P03" {
		t.Fatalf("expected migration lock timeout, got %v", err)
	}
	check(t, tx.Rollback(ctx))
	files, err := r.Status(ctx)
	check(t, err)
	for _, file := range files {
		if file.Applied != (file.Version == 1) {
			t.Fatalf("unexpected migration state after timeout: %+v", file)
		}
	}
}

// The earliest timestamp only proves that a queue might have work.
// A worker still chooses the highest priority unlocked job.
func TestPollDueUpgrade(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t)
	r := migrate.Runner{URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{Migrations()}}
	check(t, r.To(ctx, 26))
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload,priority,available_at) VALUES
 ('mail','1',0,now()-interval '1 day'),
 ('mail','2',-1,now()),
 ('mail','3',-2,now()-interval '2 days'),
 ('mail','4',-3,now()+interval '1 day')`)
	check(t, err)
	for _, version := range []migrate.Version{27, 26, 27} {
		check(t, r.To(ctx, version))
		func() {
			lock, err := db.Begin(ctx)
			check(t, err)
			defer lock.Rollback(context.Background())
			_, err = lock.Exec(ctx, "SELECT id FROM grail_jobs.pending WHERE priority=-2 FOR UPDATE")
			check(t, err)
			tx, err := db.Begin(ctx)
			check(t, err)
			defer tx.Rollback(context.Background())
			_, err = tx.Exec(ctx, "SET LOCAL statement_timeout='3s'")
			check(t, err)
			for _, want := range []int{2, 1} {
				var got int
				check(t, tx.QueryRow(ctx, "SELECT body FROM grail_jobs.poll('mail','worker',interval '1 hour',10)").Scan(&got))
				if got != want {
					t.Fatalf("migration %d: got %d, want %d", version, got, want)
				}
			}
		}()
	}
}
