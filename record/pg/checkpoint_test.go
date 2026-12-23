package pg_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/sim"
	"github.com/mbriggs/grail/internal/sqlitetest"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	appdb "github.com/mbriggs/grail/testdb"
)

func TestCheckpointContention(t *testing.T) {
	db := appdb.SQLite(t)
	db.SetMaxOpenConns(4)
	contender, openFailure := sql.Open("sqlite", "file:"+appdb.SQLitePath(t, db)+"?_pragma=busy_timeout(0)")
	if openFailure != nil {
		t.Fatal(openFailure)
	}
	defer testcases.Close(t, contender)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := db.ExecContext(ctx, "CREATE TABLE resource(n INTEGER); INSERT INTO resource VALUES(0)"); err != nil {
		t.Fatal(err)
	}
	writer, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, writer)
	if _, err = writer.ExecContext(ctx, "BEGIN IMMEDIATE; UPDATE resource SET n=n+1"); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = writer.ExecContext(ctx, "ROLLBACK") }()
	actors := sim.Actors{Do: func(ctx context.Context, s sim.Step) error {
		if s.Actor == 0 {
			writeErr := sqlitetest.TransactionFunc(ctx, contender, func(tx *sqlite.Tx) error {
				_, updateErr := tx.ExecContext(ctx, "UPDATE resource SET n=n+1")
				return updateErr
			})
			if code, ok := errors.AsType[interface {
				error
				Code() int
			}](writeErr); !ok || code.Code()&255 != 5 {
				return fmt.Errorf("expected SQLITE_BUSY, got %w", writeErr)
			}
			return nil
		}
		conn, openErr := db.Conn(ctx)
		if openErr != nil {
			return openErr
		}
		defer testcases.Close(t, conn)
		if _, setErr := conn.ExecContext(ctx, "PRAGMA busy_timeout=0"); setErr != nil {
			return setErr
		}
		if s.Actor == 1 {

			var busy, total, written int
			if readErr := conn.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &total, &written); readErr != nil || busy != 1 {
				return fmt.Errorf("checkpoint busy=%d: %w", busy, readErr)
			}
		} else {
			var n int
			if readErr := conn.QueryRowContext(ctx, "SELECT n FROM resource").Scan(&n); readErr != nil || n != 0 {
				return fmt.Errorf("uncommitted value %d: %w", n, readErr)
			}
		}
		return nil
	}}
	if err = actors.Replay(ctx, 3, 1); err != nil {
		t.Fatal(err)
	}
	if _, err = writer.ExecContext(ctx, "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	var busy, frames, copied int
	if err = writer.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &frames, &copied); err != nil || busy != 0 || frames != 0 || copied != 0 {
		t.Fatal(busy, frames, copied, err)
	}
}
