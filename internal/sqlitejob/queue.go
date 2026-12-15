// Package sqlitejob exercises the SQLite worker storage contract.
// External handlers run outside the writer transaction. An expired claim can run again.
package sqlitejob

import (
	"context"
	"crypto/rand"
	"database/sql"
	"time"

	"grail/internal/jobrun"
)

const Schema = `
CREATE TABLE grail_jobs_pending (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 queue TEXT NOT NULL,
 payload BLOB NOT NULL,
 available_at INTEGER NOT NULL DEFAULT 0,
 attempts INTEGER NOT NULL DEFAULT 0,
 failed_at INTEGER,
 failures INTEGER NOT NULL DEFAULT 0,
 last_error TEXT,
 token TEXT
) STRICT;
CREATE INDEX grail_jobs_ready ON grail_jobs_pending(queue, available_at, id) WHERE failed_at IS NULL;
CREATE INDEX grail_jobs_oldest ON grail_jobs_pending(queue, id) WHERE failed_at IS NULL;`

type writer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func Enqueue(ctx context.Context, tx writer, queue string, payload []byte) error {
	return enqueueAt(ctx, tx, queue, payload, time.Time{})
}

func enqueueAt(ctx context.Context, tx writer, queue string, payload []byte, at time.Time) error {
	// Round up so millisecond storage cannot make a future job eligible early.
	var due int64
	if !at.IsZero() {
		if at.Year() < 1 || at.Year() > 9999 {
			return errSchedule
		}
		due = at.UnixMilli()
		if at.Nanosecond()%1_000_000 != 0 {
			due++
		}
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO grail_jobs_pending(queue,payload,available_at) VALUES(?,?,?)", queue, payload, due)
	return err
}

type Claim struct {
	ID      int64
	Attempt int
	Payload []byte
	token   string
}

const (
	now      = "CAST(unixepoch('subsec') * 1000 AS INTEGER)"
	deadline = now + "+?"
	owned    = " WHERE id=? AND token=? AND available_at>" + now
)

const claimSQL = `UPDATE grail_jobs_pending
 SET token=?, attempts=attempts+1, available_at=` + deadline + `
 WHERE id=CASE WHEN EXISTS(
   SELECT 1 FROM grail_jobs_pending INDEXED BY grail_jobs_ready
   WHERE queue=?3 AND failed_at IS NULL AND available_at<=` + now + `)
 THEN coalesce(
   (SELECT min(id) FROM (SELECT id, available_at FROM grail_jobs_pending INDEXED BY grail_jobs_oldest
     WHERE queue=?3 AND failed_at IS NULL ORDER BY id LIMIT 128)
    WHERE available_at<=` + now + `),
   (SELECT min(id) FROM grail_jobs_pending INDEXED BY grail_jobs_ready
    WHERE queue=?3 AND failed_at IS NULL AND available_at<=` + now + `)) END
 RETURNING id,attempts,payload`

// Take starts with a write so selection never upgrades a stale read
// snapshot. Skip the ID probe on idle queues. Otherwise check the first
// 128 nonfailed IDs. If all are leased or scheduled, the time
// index finds the oldest eligible ID anywhere in the queue. SQLite
// evaluates 'now' once within the statement.
func Take(ctx context.Context, db *sql.DB, queue string) (Claim, error) {
	c := Claim{token: rand.Text()}
	err := db.QueryRowContext(ctx, claimSQL, c.token, jobrun.Lease.Milliseconds(), queue).Scan(&c.ID, &c.Attempt, &c.Payload)
	if err != nil {
		return Claim{}, err
	}
	return c, nil
}

var ErrLost = jobrun.ErrClaimLost

// Renew must acquire the writer before sampling the database clock.
func (c Claim) Renew(ctx context.Context, db writer) error {
	return c.apply(ctx, db, "UPDATE grail_jobs_pending SET available_at="+deadline, jobrun.Lease.Milliseconds())
}

// Release returns interrupted work after the handler has stopped. Reuse
// the attempt budget, never the claim token.
func (c Claim) Release(ctx context.Context, db writer) error {
	return c.apply(ctx, db, "UPDATE grail_jobs_pending SET available_at=0, token=NULL, attempts=attempts-1")
}

// Finish can share a transaction with the handler's database effects.
// Roll that transaction back on failure, including ErrLost.
func (c Claim) Finish(ctx context.Context, tx writer) error {
	return c.apply(ctx, tx, "DELETE FROM grail_jobs_pending")
}

func (c Claim) apply(ctx context.Context, tx writer, statement string, args ...any) error {
	result, err := tx.ExecContext(ctx, statement+owned, append(args, c.ID, c.token)...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrLost
	}
	return err
}
