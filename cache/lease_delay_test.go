package cache_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"grail/cache"
	"grail/internal/testdb"
)

// A single occupied pool slot delays the write without advancing a real
// clock. A second pool can try to take over as soon as the loader starts.
func TestSQLiteDelayedLease(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		store, other := sqliteStores(t)
		ctx := t.Context()
		conn, err := store.DB.Conn(ctx)
		check(t, err)
		defer conn.Close()
		done := make(chan error, 1)
		go func() {
			_, err := store.Fetch(ctx, "cold", cache.FetchOptions{Force: true, Lease: time.Minute}, func(ctx context.Context) ([]byte, error) {
				ctx, cancel := context.WithTimeout(ctx, time.Second)
				defer cancel()
				_, err := other.Fetch(ctx, "cold", cache.FetchOptions{}, func(context.Context) ([]byte, error) {
					return nil, errors.New("second loader acquired the delayed lease")
				})
				if err == nil {
					return nil, errors.New("expected competing fetch to wait")
				}
				if !errors.Is(err, context.DeadlineExceeded) {
					return nil, err
				}
				return []byte("owner"), nil
			})
			done <- err
		}()
		synctest.Wait()
		if store.DB.Stats().WaitCount == 0 {
			t.Fatal("claim did not wait for the pool")
		}
		time.Sleep(2 * time.Minute)
		check(t, conn.Close())
		check(t, <-done)
	})
}

// A conflict can resolve to an update or an insert. Check the deadline
// against a server timestamp taken while the first writer still holds
// the lock, independent of the time Go takes to schedule the loader.
func TestPostgresDelayedLease(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cache.Migrations())
	for _, outcome := range []string{"commit", "rollback"} {
		t.Run(outcome, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			conn, err := db.Acquire(ctx)
			check(t, err)
			defer conn.Release()
			tx, err := db.Begin(ctx)
			check(t, err)
			defer tx.Rollback(context.Background())
			check(t, (cache.Postgres{DB: tx, Namespace: outcome}).Set(ctx, "key", nil, 0))
			const lease = 50 * time.Millisecond
			waiter := cache.Postgres{DB: conn, Namespace: outcome}
			var until time.Time
			pid := int32(conn.Conn().PgConn().PID())
			done := make(chan struct{})
			defer func() { cancel(); <-done }()
			var fetchErr error
			go func() {
				defer close(done)
				_, fetchErr = waiter.Fetch(ctx, "key", cache.FetchOptions{Force: true, Lease: lease}, func(ctx context.Context) ([]byte, error) {
					err := conn.QueryRow(ctx, "SELECT refresh_until FROM grail_cache.entries WHERE namespace=$1", outcome).Scan(&until)
					return []byte("owner"), err
				})
			}()
			for {
				var blocked bool
				check(t, tx.QueryRow(ctx, "SELECT pg_backend_pid()=ANY(pg_blocking_pids($1))", pid).Scan(&blocked))
				if blocked {
					break
				}
				time.Sleep(time.Millisecond)
			}
			time.Sleep(lease)
			var release time.Time
			check(t, tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&release))
			if outcome == "commit" {
				check(t, tx.Commit(ctx))
			} else {
				check(t, tx.Rollback(ctx))
			}
			<-done
			check(t, fetchErr)
			if until.Before(release.Add(lease)) {
				t.Errorf("lease remaining at unlock %s, want at least %s", until.Sub(release), lease)
			}
		})
	}
}

// A publication can replace the claim while its acknowledgement is in
// flight. Never extend that writer's lease or run a superseded loader.
func TestDelayedLeaseReplacement(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	pool := testdb.Postgres(t, cache.Migrations())
	db := &observedQueries{DB: pool}
	store := cache.Postgres{DB: db}
	other := cache.Postgres{DB: pool}
	const lease = time.Millisecond
	db.afterQuery = func() { // initial miss
		db.afterQuery = func() { // claim committed, caller has not received it
			time.Sleep(lease)
			check(t, other.Set(ctx, "key", []byte("winner"), 0))
		}
	}
	got, err := store.Fetch(ctx, "key", cache.FetchOptions{Lease: lease}, func(context.Context) ([]byte, error) {
		return nil, errors.New("ran superseded loader")
	})
	if err != nil || string(got) != "winner" {
		t.Fatal(string(got), err)
	}
}
