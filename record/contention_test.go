//go:build !grail_sqlite

package record_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/internal/sim"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	appdb "github.com/mbriggs/grail/testdb"
)

// TestTransactionContention makes both transactions take their first
// snapshot before either tries to finish. The caller can retry a rejected
// transaction only after all of its writes have been rolled back.
func TestTransactionContention(t *testing.T) {
	for _, code := range []string{"40001", "40P01"} {
		t.Run(code, func(t *testing.T) {
			pool := testdb.Postgres(t)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			if _, err := pool.Exec(ctx, "CREATE TABLE resource(id integer primary key,n integer); INSERT INTO resource VALUES(1,0),(2,0)"); err != nil {
				t.Fatal(err)
			}
			isolation := pgx.RepeatableRead
			if code == "40P01" {
				isolation = pgx.ReadCommitted
			}
			var retries atomic.Int32
			ready := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
			actors := sim.Actors{Do: func(ctx context.Context, step sim.Step) error {
				for attempt := range 2 {
					_, err := record.TransactionTx(ctx, pool, pgx.TxOptions{IsoLevel: isolation}, func(tx pgx.Tx) (int, error) {
						if code == "40001" {
							var n int
							if err := tx.QueryRow(ctx, "SELECT n FROM resource WHERE id=1").Scan(&n); err != nil {
								return 0, err
							}
						} else if _, err := tx.Exec(ctx, "UPDATE resource SET n=n+1 WHERE id=$1", step.Actor+1); err != nil {
							return 0, err
						}
						if attempt == 0 {
							close(ready[step.Actor])
							select {
							case <-ready[1-step.Actor]:
							case <-ctx.Done():
								return 0, ctx.Err()
							}
						}
						id := 1
						if code == "40P01" {
							id = 2 - step.Actor
						}
						_, err := tx.Exec(ctx, "UPDATE resource SET n=n+1 WHERE id=$1", id)
						return 0, err
					})
					pg, ok := errors.AsType[*pgconn.PgError](err)
					if attempt != 0 || !ok || pg.Code != code {
						return err
					}
					retries.Add(1)
				}
				return errors.New("unreachable retry")
			}}
			if err := actors.Replay(ctx, 2, 1); err != nil {
				t.Fatal(err)
			}
			var a, b int
			if err := pool.QueryRow(ctx, "SELECT min(n),max(n) FROM resource").Scan(&a, &b); err != nil {
				t.Fatal(err)
			}
			if retries.Load() != 1 || b != 2 || code == "40001" && a != 0 || code == "40P01" && a != 2 {
				t.Fatal(code, retries.Load(), a, b)
			}
		})
	}
}

func TestCheckpointContention(t *testing.T) {
	db := appdb.SQLite(t)
	db.SetMaxOpenConns(4)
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
		conn, openErr := db.Conn(ctx)
		if openErr != nil {
			return openErr
		}
		defer testcases.Close(t, conn)
		if _, setErr := conn.ExecContext(ctx, "PRAGMA busy_timeout=0"); setErr != nil {
			return setErr
		}
		switch s.Actor {
		case 0:
			_, writeErr := conn.ExecContext(ctx, "UPDATE resource SET n=n+1")
			if code, ok := errors.AsType[interface {
				error
				Code() int
			}](writeErr); !ok || code.Code()&255 != 5 {
				return fmt.Errorf("expected SQLITE_BUSY, got %w", writeErr)
			}
		case 1:
			var busy, total, written int
			if readErr := conn.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &total, &written); readErr != nil || busy != 1 {
				return fmt.Errorf("checkpoint busy=%d: %w", busy, readErr)
			}
		default:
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
