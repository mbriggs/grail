// Package sqlitejob exercises the SQLite worker storage contract.
// Workers run outside the writer transaction. An expired claim can run again.
package sqlitejob

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
)

const Schema = `
CREATE TABLE grail_jobs_pending (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 queue TEXT NOT NULL,
 payload BLOB NOT NULL,
 available_at INTEGER NOT NULL DEFAULT 0,
 attempts INTEGER NOT NULL DEFAULT 0,
 token TEXT
) STRICT;
CREATE INDEX grail_jobs_ready ON grail_jobs_pending(queue, available_at, id);`

type writer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func Enqueue(ctx context.Context, tx writer, queue string, payload []byte) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO grail_jobs_pending(queue,payload) VALUES(?,?)", queue, payload)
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
	deadline = now + "+60000"
	owned    = " WHERE id=? AND token=? AND available_at>" + now
)

// Take starts with a write so selection never upgrades a stale read
// snapshot. SQLite evaluates 'now' once within the statement.
func Take(ctx context.Context, db *sql.DB, queue string) (Claim, error) {
	c := Claim{token: rand.Text()}
	err := db.QueryRowContext(ctx, `UPDATE grail_jobs_pending
 SET token=?, attempts=attempts+1, available_at=`+deadline+`
 WHERE id=(SELECT id FROM grail_jobs_pending
 WHERE queue=? AND available_at<=`+now+`
 ORDER BY id LIMIT 1)
 RETURNING id,attempts,payload`, c.token, queue).Scan(&c.ID, &c.Attempt, &c.Payload)
	if err != nil {
		return Claim{}, err
	}
	return c, nil
}

var ErrLost = errors.New("sqlitejob: claim lost")

// Renew must acquire the writer before sampling the database clock.
func (c Claim) Renew(ctx context.Context, db *sql.DB) error {
	return c.apply(ctx, db, "UPDATE grail_jobs_pending SET available_at="+deadline)
}

// Release returns interrupted work after the handler has stopped. Reuse
// the attempt budget, never the claim token.
func (c Claim) Release(ctx context.Context, db *sql.DB) error {
	return c.apply(ctx, db, "UPDATE grail_jobs_pending SET available_at=0, token=NULL, attempts=attempts-1")
}

// Finish can share a transaction with the handler's database effects.
// Roll that transaction back on failure, including ErrLost.
func (c Claim) Finish(ctx context.Context, tx writer) error {
	return c.apply(ctx, tx, "DELETE FROM grail_jobs_pending")
}

func (c Claim) apply(ctx context.Context, tx writer, statement string) error {
	result, err := tx.ExecContext(ctx, statement+owned, c.ID, c.token)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrLost
	}
	return err
}
