package sqlite_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"testing"

	"github.com/mbriggs/grail/record/sqlite"
	modern "modernc.org/sqlite"
)

// Keep the real SQLite transaction and change only what database/sql
// learns about its outcome. A driver can return several errors together.
type commitConnector struct {
	base  driver.Driver
	reply func(error) error
}

func (c commitConnector) Driver() driver.Driver { return c.base }
func (c commitConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.base.Open(":memory:")
	if err != nil {
		return nil, err
	}
	return commitConn{conn, c.reply}, nil
}

type commitConn struct {
	driver.Conn
	reply func(error) error
}

func (c commitConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	conn := c.Conn.(driver.ConnBeginTx)
	tx, err := conn.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return commitTx{tx, c.reply}, nil
}

type commitTx struct {
	driver.Tx
	reply func(error) error
}

func (tx commitTx) Commit() error { return tx.reply(tx.Tx.Commit()) }

func TestDeferredCommitReply(t *testing.T) {
	t.Parallel()
	var unrelated error
	unknown := errors.New("commit outcome unavailable")
	for _, tc := range []struct {
		name            string
		reply           func(error) error
		rollbacks, rows int
	}{
		{"wrapped", func(err error) error { return fmt.Errorf("commit: %w", err) }, 1, 0},
		{"opaque", func(error) error { return unknown }, 0, 0},
		{"joined", func(err error) error { return errors.Join(unknown, err) }, 0, 0},
		{"joined after commit", func(err error) error { return errors.Join(unknown, unrelated, err) }, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			db := sql.OpenDB(commitConnector{&modern.Driver{}, tc.reply})
			defer db.Close()
			db.SetMaxOpenConns(1)
			_, err := db.ExecContext(ctx, `PRAGMA foreign_keys=ON;
 CREATE TABLE owners(id INTEGER PRIMARY KEY);
 CREATE TABLE children(owner INTEGER REFERENCES owners(id) DEFERRABLE INITIALLY DEFERRED)`)
			must(t, err)
			if tc.rows == 1 {
				// The extra failure concerns a separate statement, while the
				// transaction itself will commit and lose its acknowledgment.
				_, unrelated = db.ExecContext(ctx, "INSERT INTO children VALUES(2)")
				var code *modern.Error
				if !errors.As(unrelated, &code) || code.Code() != 787 {
					t.Fatal(unrelated)
				}
				_, err = db.ExecContext(ctx, "INSERT INTO owners VALUES(1)")
				must(t, err)
			}
			rolled := 0
			n, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
				return sqlite.Transaction(ctx, tx, func(child *sqlite.Tx) (int, error) {
					must(t, sqlite.AfterCommit(child, func() { t.Error("announced unconfirmed commit") }))
					must(t, sqlite.AfterRollback(child, func() { rolled++ }))
					_, err := child.ExecContext(ctx, "INSERT INTO children VALUES(1)")
					must(t, err)
					return 1, nil
				})
			})
			if err == nil || n != 0 || rolled != tc.rollbacks {
				t.Errorf("result %d, rollback callbacks %d, error %v", n, rolled, err)
			}
			var count int
			must(t, db.QueryRowContext(ctx, "SELECT count(*) FROM children").Scan(&count))
			if count != tc.rows {
				t.Fatalf("%d rows survived", count)
			}
		})
	}
}
