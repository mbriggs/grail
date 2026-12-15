package sqlitejob

import (
	"context"
	"errors"
	"testing"

	"grail/internal/jobrun"
	"grail/record/sqlite"
)

func TestTransactionalDelivery(t *testing.T) {
	for _, mode := range []string{"commit", "retry", "panic", "lost", "rollback failure", "malformed"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			db, other := openQueue(t)
			const q Queue[int] = "labels"
			if _, err := db.ExecContext(ctx, "CREATE TABLE printed(revision INTEGER)"); err != nil {
				t.Fatal(err)
			}
			var calls, commits, rollbacks int
			failure := errors.New("printer")
			handle := func(ctx context.Context, tx *sqlite.Tx, id int64, revision int) error {
				calls++
				if id <= 0 || revision != 2 {
					t.Errorf("job %d revision %d", id, revision)
				}
				if err := sqlite.AfterCommit(tx, func() { commits++ }); err != nil {
					return err
				}
				if err := sqlite.AfterRollback(tx, func() { rollbacks++ }); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, "INSERT INTO printed VALUES(?)", revision); err != nil {
					return err
				}
				switch mode {
				case "retry":
					return failure
				case "panic":
					panic(failure)
				case "lost":
					_, err := tx.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=0")
					return err
				case "rollback failure":
					if _, err := tx.ExecContext(ctx, "ROLLBACK"); err != nil {
						return err
					}
					return failure
				}
				return nil
			}
			if q.PollTx(db, nil) != nil || q.PollTx(nil, handle) != nil || Queue[int]("").PollTx(db, handle) != nil {
				t.Fatal("invalid poller accepted")
			}
			poll := q.PollTx(db, handle)
			if worked, err := poll(ctx); worked || err != nil {
				t.Fatal(worked, err)
			}
			if mode == "malformed" {
				if err := Queue[string](q).Enqueue(ctx, other, "bad"); err != nil {
					t.Fatal(err)
				}
			} else if err := q.Enqueue(ctx, other, 2); err != nil {
				t.Fatal(err)
			}
			worked, err := poll(ctx)
			var printed, pending, leased, parked int
			if e := other.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM printed),count(*),count(token),count(failed_at) FROM grail_jobs_pending`).Scan(&printed, &pending, &leased, &parked); e != nil {
				t.Fatal(e)
			}
			if !worked {
				t.Fatal(err)
			}
			if mode == "commit" {
				if err != nil || calls != 1 || commits != 1 || rollbacks != 0 || printed != 1 || pending != 0 {
					t.Fatal(err, calls, commits, rollbacks, printed, pending)
				}
				return
			}
			a := jobrun.Attempt(err)
			storage := mode == "lost" || mode == "rollback failure"
			if a == nil || a.Recorded == storage || printed != 0 || pending != 1 || (leased == 1) != storage || (parked == 1) != (mode == "malformed") || commits != 0 {
				t.Fatal(err, printed, pending, leased, parked, commits)
			}
			if mode == "malformed" {
				if calls != 0 || !errors.Is(err, jobrun.ErrInvalidPayload) {
					t.Fatal(calls, err)
				}
				return
			}
			if calls != 1 || (!storage && rollbacks != 1) {
				t.Fatal(calls, rollbacks)
			}
			if mode == "lost" && !errors.Is(err, ErrLost) || (mode == "retry" || mode == "rollback failure") && !errors.Is(err, failure) {
				t.Fatal(err)
			}
		})
	}
}

func TestTransactionRechecksClaim(t *testing.T) {
	ctx := t.Context()
	db, other := openQueue(t)
	if err := Enqueue(ctx, db, "labels", []byte("1")); err != nil {
		t.Fatal(err)
	}
	old, err := Take(ctx, db, "labels")
	if err != nil {
		t.Fatal(err)
	}
	expire(t, other)
	next, err := Take(ctx, other, "labels")
	if err != nil {
		t.Fatal(err)
	}
	r := Runner{Queue: "labels", Attempts: 5}
	err = r.transaction(ctx, db, old, func(*sqlite.Tx) error { t.Error("stale handler ran"); return nil })
	if !errors.Is(err, ErrLost) {
		t.Fatal(err)
	}
	if err := next.Finish(ctx, other); err != nil {
		t.Fatal(err)
	}
}

// The label insert and acknowledgement both succeed before SQLite checks
// the foreign key. Only the original claim may survive the rejected commit.
func TestRejectedLabelCommit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	const q Queue[int] = "labels"
	if _, err := db.ExecContext(ctx, `
		PRAGMA foreign_keys=ON;
		CREATE TABLE stock(revision INTEGER PRIMARY KEY);
		CREATE TABLE printed(job INTEGER PRIMARY KEY, revision INTEGER
			REFERENCES stock(revision) DEFERRABLE INITIALLY DEFERRED);`); err != nil {
		t.Fatal(err)
	}
	if err := q.Enqueue(ctx, other, 2); err != nil {
		t.Fatal(err)
	}
	var commits, rollbacks, inserts int
	poll := q.PollTx(db, func(ctx context.Context, tx *sqlite.Tx, id int64, revision int) error {
		if err := sqlite.AfterCommit(tx, func() { commits++ }); err != nil {
			return err
		}
		if err := sqlite.AfterRollback(tx, func() { rollbacks++ }); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO printed VALUES(?,?)", id, revision); err != nil {
			return err
		}
		inserts++
		return nil
	})
	worked, err := poll(ctx)
	a := jobrun.Attempt(err)
	const foreignKeyConstraint = 787 // SQLITE_CONSTRAINT_FOREIGNKEY
	var constraint interface{ Code() int }
	if !worked || a == nil || a.Recorded || !errors.As(err, &constraint) || constraint.Code() != foreignKeyConstraint {
		t.Fatalf("expected deferred foreign key rejection, got worked=%v err=%v", worked, err)
	}
	var id int64
	if err := other.QueryRowContext(ctx, `SELECT id FROM grail_jobs_pending
		WHERE attempts=1 AND token IS NOT NULL AND last_error IS NULL
		AND failed_at IS NULL AND NOT EXISTS (SELECT 1 FROM printed)`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if inserts != 1 || commits != 0 || rollbacks != 1 {
		t.Fatal(inserts, commits, rollbacks)
	}
	if _, err := other.ExecContext(ctx, "INSERT INTO stock VALUES(2)"); err != nil {
		t.Fatal(err)
	}
	if worked, err := poll(ctx); worked || err != nil {
		t.Fatal("premature redelivery", worked, err)
	}
	expire(t, other)
	if worked, err := poll(ctx); !worked || err != nil {
		t.Fatal("redelivery", worked, err)
	}
	var printed, pending int
	if err := other.QueryRowContext(ctx, `SELECT count(*), (SELECT count(*) FROM grail_jobs_pending)
		FROM printed WHERE job=? AND revision=2`, id).Scan(&printed, &pending); err != nil {
		t.Fatal(err)
	}
	if printed != 1 || pending != 0 || inserts != 2 || commits != 1 || rollbacks != 1 {
		t.Fatal(printed, pending, inserts, commits, rollbacks)
	}
}
