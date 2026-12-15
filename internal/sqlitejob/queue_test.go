package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// TestDelayedWrite replays the Lease.tla histories on separate WAL
// connections. A failed write leaves an old claim available to the caller.
func TestDelayedWrite(t *testing.T) {
	for _, op := range []struct {
		name string
		run  func(Claim, context.Context, *sql.DB) error
	}{
		{"renew", Claim.Renew},
		{"finish", func(c Claim, ctx context.Context, db *sql.DB) error { return c.Finish(ctx, db) }},
		{"release", Claim.Release},
	} {
		for _, history := range []string{"live", "expired", "reclaimed", "drained"} {
			t.Run(op.name+"/"+history, func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()
				path := filepath.Join(t.TempDir(), "jobs.db")
				open := func() *sql.DB {
					t.Helper()
					db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(0)&_txlock=immediate")
					if err != nil {
						t.Fatal(err)
					}
					db.SetMaxOpenConns(1)
					t.Cleanup(func() { db.Close() })
					return db
				}
				a, b := open(), open()
				if _, err := a.ExecContext(ctx, Schema); err != nil {
					t.Fatal(err)
				}
				if err := Enqueue(ctx, a, "labels", []byte("tea")); err != nil {
					t.Fatal(err)
				}
				take := func(db *sql.DB, attempt int) Claim {
					t.Helper()
					c, err := Take(ctx, db, "labels")
					if err != nil || c.Attempt != attempt || string(c.Payload) != "tea" {
						t.Fatal(c, err)
					}
					return c
				}
				first := take(a, 1)
				tx, err := b.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				err = op.run(first, ctx, a)
				if busy, ok := errors.AsType[*sqlite.Error](err); !ok || busy.Code() != sqlite3.SQLITE_BUSY {
					t.Fatalf("expected writer contention, got %v", err)
				}
				if history == "expired" || history == "reclaimed" {
					if _, err := tx.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=0"); err != nil {
						t.Fatal(err)
					}
				}
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
				if history == "live" {
					checkLive(t, first, a, b, op.name)
					return
				}
				var next Claim
				switch history {
				case "drained":
					if err := first.Release(ctx, a); err != nil {
						t.Fatal(err)
					}
					next = take(b, 1)
				case "reclaimed":
					next = take(b, 2)
				}
				if err := op.run(first, ctx, a); !errors.Is(err, ErrLost) {
					t.Fatalf("stale write: %v", err)
				}
				if history == "expired" {
					next = take(b, 2)
				}
				if next.ID != first.ID || next.token == first.token {
					t.Fatal("replacement identity")
				}
				if err := next.Finish(ctx, b); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func checkLive(t *testing.T, c Claim, a, b *sql.DB, operation string) {
	t.Helper()
	ctx := t.Context()
	switch operation {
	case "renew":
		if _, err := b.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at="+now+"+30000"); err != nil {
			t.Fatal(err)
		}
		if err := c.Renew(ctx, a); err != nil {
			t.Fatal(err)
		}
		var remaining int64
		if err := b.QueryRowContext(ctx, "SELECT available_at-"+now+" FROM grail_jobs_pending").Scan(&remaining); err != nil || remaining <= 30000 || remaining > 60000 {
			t.Fatal(remaining, err)
		}
	case "release":
		if err := c.Release(ctx, a); err != nil {
			t.Fatal(err)
		}
		next, err := Take(ctx, b, "labels")
		if err != nil || next.Attempt != 1 || next.token == c.token {
			t.Fatal(next, err)
		}
		return
	case "finish":
		if err := c.Finish(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Take(ctx, b, "labels"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}
