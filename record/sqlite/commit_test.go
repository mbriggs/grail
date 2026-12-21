package sqlite_test

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	modern "modernc.org/sqlite"
)

func TestDeferredCommitReply(t *testing.T) {
	t.Parallel()
	var unrelated error
	unknown := errors.New("commit outcome unavailable")
	for _, tc := range []struct {
		reply           func(error) error
		name            string
		rollbacks, rows int
	}{
		{name: "wrapped", reply: func(err error) error { return fmt.Errorf("commit: %w", err) }, rollbacks: 1, rows: 0},
		{name: "opaque", reply: func(error) error { return unknown }, rollbacks: 0, rows: 0},
		{name: "joined", reply: func(err error) error { return errors.Join(unknown, err) }, rollbacks: 0, rows: 0},
		{name: "joined after commit", reply: func(err error) error { return errors.Join(unknown, unrelated, err) }, rollbacks: 0, rows: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			db := sql.OpenDB(testdb.SQLiteReplies{Base: &modern.Driver{}, DSN: ":memory:", Commit: tc.reply})
			defer testcases.Close(t, db)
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
					must(t, child.AfterCommit(func() { t.Error("announced unconfirmed commit") }))
					must(t, record.AfterRollback(child, func() { rolled++ }))
					_, execErr := child.ExecContext(ctx, "INSERT INTO children VALUES(1)")
					must(t, execErr)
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
