package sqlite_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	modern "modernc.org/sqlite"
)

type policyConnector struct {
	base    driver.Driver
	failure error
}

func (c policyConnector) Driver() driver.Driver { return c.base }
func (c policyConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.base.Open(":memory:")
	if err != nil {
		return nil, err
	}
	return policyConn{conn, conn.(driver.ConnBeginTx), c.failure}, nil
}

type policyConn struct {
	driver.Conn
	driver.ConnBeginTx
	failure error
}

func (c policyConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if query == "PRAGMA query_only = 0" {
		return nil, c.failure
	}
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

func TestSnapshotResetFailureDiscardsReservation(t *testing.T) {
	failure := errors.New("restore failed")
	db := sql.OpenDB(policyConnector{&modern.Driver{}, failure})
	defer func() { must(t, db.Close()) }()
	db.SetMaxOpenConns(1)
	_, err := sqlite.Snapshot(t.Context(), sqlite.Wrap(db), func(record.DB) (int, error) { return 1, nil })
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if n := db.Stats().OpenConnections; n != 0 {
		t.Fatalf("retained %d connections after failed reset", n)
	}
	// A caller that expects a missing row must still see the cleanup failure.
	_, err = sqlite.Snapshot(t.Context(), sqlite.Wrap(db), func(record.DB) (int, error) { return 0, sql.ErrNoRows })
	if !errors.Is(err, sql.ErrNoRows) || !errors.Is(err, failure) {
		t.Fatal(err)
	}
	_, err = db.ExecContext(t.Context(), "CREATE TABLE writable (id INTEGER)")
	must(t, err)
}
