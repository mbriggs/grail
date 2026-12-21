package pg_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/internal/sim"
	"github.com/mbriggs/grail/internal/testdb"
	pgdb "github.com/mbriggs/grail/record/pg"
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
			var firstAttempts sync.WaitGroup
			firstAttempts.Add(2)
			ready := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
			actors := sim.Actors{Do: func(ctx context.Context, step sim.Step) error {
				for attempt := range 2 {
					_, err := pgdb.Transaction(ctx, pool, pgx.TxOptions{IsoLevel: isolation}, func(tx pgx.Tx) (int, error) {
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
					if attempt != 0 {
						return err
					}
					firstAttempts.Done()
					pg, ok := errors.AsType[*pgconn.PgError](err)
					if !ok || pg.Code != code {
						return err
					}
					// An immediate retry can reacquire the released row before the
					// survivor updates it, creating a second deadlock.
					firstAttempts.Wait()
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
