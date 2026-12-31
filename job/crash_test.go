package job_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testcases"
	fixtures "github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

type crashWorker struct {
	enqueue func(int) error
	run     func(string) (bool, error)
	expire  func() error
	state   func() (int64, int, int, error)
	target  string
}

// A worker can die while its PostgreSQL backend still has the row locked.
// Reproduce that interval without depending on backend or process scheduling.
func TestRecoveryBeforeBackendExit(t *testing.T) {
	db := fixtures.Postgres(t, job.Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const q job.Queue[int] = "refresh"
	if err := q.SubmitWith(ctx, pg.Wrap(db), 7, job.Options{Concurrency: job.Concurrency{Key: "refresh", Limit: 1}}); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer fixtures.RollbackContext(ctx, t, tx)
	var first, retry int64
	ran, err := pollOne(ctx, tx, q.HandleTx(func(ctx context.Context, _ record.Tx, id int64, n int) error {
		first = id
		if n != 7 {
			return fmt.Errorf("first payload %d", n)
		}
		return nil
	}))
	if err != nil || !ran || first == 0 {
		t.Fatal(ran, first, err)
	}
	recoverJob := func(_ context.Context, _ record.Tx, id int64, n int) error {
		retry = id
		if n != 7 {
			return fmt.Errorf("retry payload %d", n)
		}
		return nil
	}
	if worked, pollErr := pollOne(ctx, db, q.HandleTx(recoverJob)); worked || pollErr != nil || retry != 0 {
		t.Fatal("locked job", worked, retry, pollErr)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if worked, pollErr := pollOne(ctx, db, q.HandleTx(recoverJob)); !worked || pollErr != nil || retry != first {
		t.Fatal("rolled back job", worked, first, retry, pollErr)
	}
}

const receipts = "CREATE TABLE receipts(job_id bigint PRIMARY KEY, item integer UNIQUE NOT NULL)"

// Check both sides of the commit boundary in a separate process. Expire
// abandoned leases explicitly so the test never sleeps for a lease period.
func TestWorkerCrashRecovery(t *testing.T) {
	if engine := os.Getenv("GRAIL_CRASH_ENGINE"); engine != "" {
		worker := openCrashWorker(t, engine, os.Getenv("GRAIL_CRASH_DB"))
		ran, err := worker.run(os.Getenv("GRAIL_CRASH_STEP"))
		t.Fatalf("worker returned before kill: ran=%t err=%v", ran, err)
	}
	for _, engine := range []string{"postgres", "sqlite"} {
		t.Run(engine, func(t *testing.T) {
			w := openCrashWorker(t, engine, "")
			for i, point := range []string{"claimed", "writing", "committed"} {
				if err := w.enqueue(i + 1); err != nil {
					t.Fatal(err)
				}
				id, waiting, done, err := w.state()
				if err != nil || waiting != 1 || done != i || id == 0 {
					t.Fatal("enqueue", id, waiting, done, err)
				}
				if killErr := testcases.KillChild(t.Context(), "TestWorkerCrashRecovery",
					"GRAIL_CRASH_ENGINE="+engine, "GRAIL_CRASH_DB="+w.target, "GRAIL_CRASH_STEP="+point); killErr != nil {
					t.Fatal(point, killErr)
				}
				pending, count, delivered, err := w.state()
				if err != nil {
					t.Fatal(err)
				}
				if point != "committed" {
					if pending != id || count != 1 || delivered != i {
						t.Fatal(point, "partial effects or lost claim", pending, count, delivered)
					}
					if ran, err := w.run("recover"); ran || err != nil {
						t.Fatal(point, "somebody took a live claim", ran, err)
					}
					if err := w.expire(); err != nil {
						t.Fatal(err)
					}
					if ran, err := w.run("recover"); !ran || err != nil {
						t.Fatal(point, "cannot redeliver", ran, err)
					}
				}
				if ran, err := w.run("recover"); ran || err != nil {
					t.Fatal(point, "duplicate delivery", ran, err)
				}
				if _, count, delivered, err := w.state(); err != nil || count != 0 || delivered != i+1 {
					t.Fatal(point, "unbalanced state", count, delivered, err)
				}
			}
		})
	}
}

func openCrashWorker(t *testing.T, engine, target string) crashWorker {
	t.Helper()
	ctx := t.Context()
	opts := job.Options{Concurrency: job.Concurrency{Key: "printer", Limit: 1}}
	claim := func(ctx context.Context, _ int64, _ int) error { return testcases.AwaitKill(ctx) }
	effect := func(ctx context.Context, point string, after func(func()) error) error {
		switch point {
		case "writing":
			return testcases.AwaitKill(ctx)
		case "committed":
			return after(func() { _ = testcases.AwaitKill(ctx) })
		case "recover":
			return nil
		default:
			return fmt.Errorf("unexpected crash point %q", point)
		}
	}
	if engine == "postgres" {
		const queue job.Queue[int] = "print"
		var db *pgxpool.Pool
		if target == "" {
			db = fixtures.Postgres(t, job.Migrations())
			target = db.Config().ConnString()
			if _, err := db.Exec(ctx, receipts); err != nil {
				t.Fatal(err)
			}
		} else {
			pool, err := pgxpool.New(ctx, target)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(pool.Close)
			db = pool
		}
		return crashWorker{
			target: target,
			enqueue: func(n int) error {
				return queue.SubmitWith(ctx, pg.Wrap(db), n, opts)
			},
			run: func(point string) (bool, error) {
				if point == "claimed" {
					return pollOne(ctx, db, queue.Handle(claim))
				}
				return pollOne(ctx, db, queue.HandleTx(func(ctx context.Context, tx record.Tx, id int64, n int) error {
					if _, err := tx.Exec(ctx, "INSERT INTO receipts VALUES ($1,$2)", id, n); err != nil {
						return err
					}
					return effect(ctx, point, tx.AfterCommit)
				}))
			},
			expire: func() error {
				_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=clock_timestamp() WHERE claim_token IS NOT NULL")
				return err
			},
			state: func() (int64, int, int, error) {
				var id int64
				var pending, done int
				// Wait for the killed backend before the next SKIP LOCKED poll.
				read, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				err := db.QueryRow(read, `SELECT coalesce(min(id),0),count(*),(SELECT count(*) FROM receipts)
                 FROM (SELECT id FROM grail_jobs.pending FOR UPDATE) ready`).Scan(&id, &pending, &done)
				return id, pending, done, err
			},
		}
	}

	const queue job.Queue[int] = "print"
	var db *sql.DB
	if target == "" {
		db = testdb.SQLite(t, job.SQLiteMigrations())
		target = testdb.SQLitePath(t, db)
		if _, err := db.ExecContext(ctx, receipts); err != nil {
			t.Fatal(err)
		}
	} else {
		pool, err := sqlite.OpenPool(ctx, target)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := pool.Close(); err != nil {
				t.Error(err)
			}
		})
		db = pool
	}
	return crashWorker{
		target:  target,
		enqueue: func(n int) error { return queue.SubmitWith(ctx, sqlite.Wrap(db), n, opts) },
		run: func(point string) (bool, error) {
			if point == "claimed" {
				registered, registerErr := queue.Handle(claim).Poll(sqlite.Wrap(db))
				if registerErr != nil {
					return false, registerErr
				}
				return registered(ctx)
			}
			registered, registerErr := queue.HandleTx(func(ctx context.Context, tx record.Tx, id int64, n int) error {
				if _, err := tx.Exec(ctx, "INSERT INTO receipts VALUES (?,?)", id, n); err != nil {
					return err
				}
				return effect(ctx, point, tx.AfterCommit)
			}).Poll(sqlite.Wrap(db))
			if registerErr != nil {
				return false, registerErr
			}
			return registered(ctx)
		},
		expire: func() error {
			_, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=0 WHERE token IS NOT NULL")
			return err
		},
		state: func() (int64, int, int, error) {
			var id int64
			var pending, done int
			err := db.QueryRowContext(ctx, "SELECT coalesce(min(id),0),count(*),(SELECT count(*) FROM receipts) FROM grail_jobs_pending").Scan(&id, &pending, &done)
			return id, pending, done, err
		},
	}
}

func pollOne(ctx context.Context, db pg.DB, h job.Handler) (bool, error) {
	poll, err := h.Poll(pg.Wrap(db))
	if err != nil {
		return false, err
	}
	return poll(ctx)
}
