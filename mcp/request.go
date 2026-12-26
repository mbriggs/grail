package mcp

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

const (
	// requestLife is how long a Server remembers what it did for a request ID.
	requestLife = 48 * time.Hour
	sweepSize   = 500
)

// request names one call. An agent chooses the ID of a Once write, and the Server that
// of a confirmation, so their kinds keep them apart.
type request struct {
	actor, kind, id, tool, args string
}

// claim is a request that this call may carry out.
type claim struct {
	id     int64
	holder string
}

func named(db record.DB, query string) string {
	if db.Dialect() == arel.SQLite {
		return strings.ReplaceAll(query, "mcp.requests", "grail_mcp_requests")
	}
	return strings.ReplaceAll(query, "mcp.requests", "grail_mcp.requests")
}

// take claims a request in one statement, and waits for a call that is claiming the same
// one. It takes over from a call whose time ran out. If neither works, it returns the
// result of the earlier call.
func (q request) take(ctx context.Context, db record.DB, now time.Time, hold time.Duration) (c claim, result string, err error) {
	c.holder = rand.Text()
	err = record.ScanRow(ctx, db, named(db, `INSERT INTO mcp.requests AS r (actor,kind,request_id,tool,args,holder,held_until,created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
 ON CONFLICT (actor,kind,request_id) DO UPDATE SET holder=excluded.holder,held_until=excluded.held_until
 WHERE r.result IS NULL AND r.held_until<=$8 AND r.tool=excluded.tool AND r.args=excluded.args RETURNING id`),
		[]any{q.actor, q.kind, q.id, q.tool, q.args, c.holder, now.Add(hold).Unix(), now.Unix()}, &c.id)
	if !errors.Is(err, sql.ErrNoRows) {
		return c, "", err
	}
	var tool, args string
	var saved sql.NullString
	err = record.ScanRow(ctx, db, named(db, `SELECT tool,args,result FROM mcp.requests WHERE actor=$1 AND kind=$2 AND request_id=$3`), []any{q.actor, q.kind, q.id}, &tool, &args, &saved)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return c, "", underWay() // The other call failed just now.
	case err != nil:
		return c, "", err
	case tool != q.tool || args != q.args:
		return c, "", &Error{Code: InvalidParams, Message: "request_id " + q.id + " was sent with another call; choose a new one", Pointer: "/request_id"}
	case !saved.Valid:
		return c, "", underWay()
	}
	return c, saved.String, nil
}

func underWay() *Error {
	return &Error{Code: Conflict, Message: "this request is still being carried out; send it again soon"}
}

// keep locks a claim until the transaction ends, or fails if another call took over.
func (c claim) keep(ctx context.Context, tx record.Tx) error {
	n, err := tx.Exec(ctx, named(tx, `UPDATE mcp.requests SET holder=holder WHERE id=$1 AND holder=$2 AND result IS NULL`), c.id, c.holder)
	if err == nil && n != 1 {
		return &Error{Code: Conflict, Message: "this took so long that another call took over; send it again for that one's answer"}
	}
	return err
}

func (c claim) save(ctx context.Context, tx record.Tx, answer map[string]any) error {
	data, err := encode(answer)
	if err != nil {
		return err
	}
	n, err := tx.Exec(ctx, named(tx, `UPDATE mcp.requests SET result=$1 WHERE id=$2 AND holder=$3 AND result IS NULL`), string(data), c.id, c.holder)
	if err == nil && n != 1 {
		return fmt.Errorf("mcp: request %d was lost", c.id)
	}
	return err
}

// free lets the request be made again.
func (c claim) free(ctx context.Context, db record.DB) error {
	_, err := db.Exec(ctx, named(db, `DELETE FROM mcp.requests WHERE id=$1 AND holder=$2 AND result IS NULL`), c.id, c.holder)
	return err
}

// Sweep returns a job for the worker, which deletes requests after two days. Until it
// runs, an ID that was used stays used.
//
//	job.MaintenancePoll(mcp.Sweep(db))
func Sweep(db record.DB) func(context.Context) (count int64, more bool, err error) {
	return func(ctx context.Context) (int64, bool, error) { return sweep(ctx, db, time.Now()) }
}

// sweep checks held_until again on the row itself, since a call can take it over while
// this waits for its lock.
func sweep(ctx context.Context, db record.DB, now time.Time) (int64, bool, error) {
	n, err := db.Exec(ctx, named(db, `DELETE FROM mcp.requests WHERE id IN (SELECT id FROM mcp.requests WHERE created_at<=$1 AND held_until<=$2 ORDER BY created_at LIMIT $3) AND held_until<=$2`),
		now.Add(-requestLife).Unix(), now.Unix(), sweepSize)
	return n, n == sweepSize, err
}

// newID is a random UUID.
func newID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
