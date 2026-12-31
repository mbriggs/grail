package job

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	sqlite3 "modernc.org/sqlite/lib"
)

// Retry a real busy BEGIN IMMEDIATE once, with a deterministic cancellation
// point in place of the driver's busy timeout.
type busyConnector struct {
	base driver.Driver
	busy func()
	path string
}

func (c busyConnector) Driver() driver.Driver { return c.base }
func (c busyConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.base.Open(c.path + "?_txlock=immediate&_pragma=busy_timeout(0)")
	if err != nil {
		return nil, err
	}
	return busyConn{conn, c.busy}, nil
}

type busyConn struct {
	driver.Conn
	busy func()
}

func (c busyConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	conn := c.Conn.(driver.ConnBeginTx)
	tx, err := conn.BeginTx(ctx, opts)
	var code interface{ Code() int }
	if !errors.As(err, &code) || code.Code() != sqlite3.SQLITE_BUSY {
		return tx, err
	}
	c.busy()
	return conn.BeginTx(ctx, opts)
}

func TestCanceledWriter(t *testing.T) {
	t.Parallel()
	for _, grace := range []bool{false, true} {
		name := "caller"
		if grace {
			name = "shutdown"
		}
		t.Run(name, func(t *testing.T) {
			db, other := openQueue(t)
			ctx := t.Context()
			if err := enqueue(ctx, db, "q", []byte("tea")); err != nil {
				t.Fatal(err)
			}
			first, err := takeLease(ctx, db, "q")
			if err != nil {
				t.Fatal(err)
			}
			path := testdb.SQLitePath(t, db)
			lock, err := other.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer testcases.Rollback(t, lock)
			work, cancel := context.WithCancelCause(ctx)
			defer cancel(nil)
			waiting := sql.OpenDB(busyConnector{base: db.Driver(), path: path, busy: func() {
				if grace {
					cancel(jobrun.ErrGraceExpired)
				} else {
					cancel(nil)
				}
				if rollbackErr := lock.Rollback(); rollbackErr != nil {
					t.Fatal(rollbackErr)
				}
			}})
			defer testcases.Close(t, waiting)
			r := sqliteClaimRunner{Queue: "q", Policy: jobrun.Policy{Attempts: 1}}
			err = r.transaction(work, waiting, first, func(context.Context, *sqlite.Tx) error { t.Error("ran canceled handler"); return nil })
			if work.Err() == nil || (grace && err != nil) || (!grace && !errors.Is(err, context.Canceled)) {
				t.Fatalf("context %v, transaction %v", work.Err(), err)
			}
			next, err := takeLease(ctx, other, "q")
			if err != nil || next.ID != first.ID || next.Attempt != 1 {
				t.Fatalf("redelivery %+v, %v", next, err)
			}
			if err := first.release(ctx, db); !errors.Is(err, ErrClaimLost) {
				t.Fatalf("stale release: %v", err)
			}
			if err := next.complete(ctx, other); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestNilTxHandler(t *testing.T) {
	t.Parallel()
	db, _ := openQueue(t)
	ctx := t.Context()
	if err := enqueue(ctx, db, "q", []byte("tea")); err != nil {
		t.Fatal(err)
	}
	r := sqliteClaimRunner{Queue: "q", Policy: jobrun.Policy{Attempts: 1}}
	if worked, err := r.handleTx(nil).poll(ctx, db); worked || !errors.Is(err, errSQLiteSchedule) {
		t.Fatalf("worked %v, error %v", worked, err)
	}
	if c, err := takeLease(ctx, db, "q"); err != nil || c.Attempt != 1 {
		t.Fatalf("claim %+v, %v", c, err)
	}
}
