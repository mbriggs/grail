package cache_test

import (
	"context"
	"crypto/sha256"
	"sync"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

// Move the deadline past the waiting statement's start but before unlock.
// The initial writer is invisible to the waiter until commit.
func TestCounterWindowAfterLock(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cache.Migrations())
	for _, op := range []string{"add", "initialize", "replace"} {
		t.Run(op, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			conn, err := db.Acquire(ctx)
			check(t, err)
			defer conn.Release()
			tx, err := db.Begin(ctx)
			check(t, err)
			defer testdb.Rollback(t, tx)
			check(t, (cache.Store{DB: pg.Wrap(tx)}).WriteCounter(ctx, op, 41, time.Hour))
			waiter := cache.Store{DB: pg.Wrap(conn)}
			pid := conn.Conn().PgConn().PID()
			const ttl = time.Minute
			var n int64
			var wrote bool
			var failure error
			done := make(chan struct{})
			defer func() { cancel(); <-done }()
			go func() {
				defer close(done)
				switch op {
				case "add":
					n, failure = waiter.Increment(ctx, op, ttl)
				case "initialize":
					wrote, failure = waiter.WriteCounterIfAbsent(ctx, op, 1, ttl)
				case "replace":
					failure = waiter.WriteCounter(ctx, op, 1, ttl)
				}
			}()
			testdb.WaitForBlock(t, ctx, tx, pid, done)
			key := sha256.Sum256([]byte(op))
			var cutoff time.Time
			check(t, tx.QueryRow(ctx, "UPDATE grail_cache.counters SET expires_at=clock_timestamp() WHERE key=$1 RETURNING expires_at", key[:]).Scan(&cutoff))
			check(t, tx.Commit(ctx))
			<-done
			check(t, failure)
			if op == "add" && n != 1 || op == "initialize" && !wrote {
				t.Fatalf("used expired window: result %d, wrote %t", n, wrote)
			}
			var until time.Time
			var stored int64
			check(t, db.QueryRow(ctx, "SELECT value,expires_at FROM grail_cache.counters WHERE key=$1", key[:]).Scan(&stored, &until))
			if stored != 1 || until.Before(cutoff.Add(ttl)) {
				t.Fatalf("new window: count %d, %v left", stored, until.Sub(cutoff))
			}
		})
	}
}

func TestCounterWindow(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cache.Migrations())
	ctx := t.Context()
	c := cache.Store{DB: pg.Wrap(db)}
	if _, err := c.Increment(ctx, "k", time.Nanosecond); err == nil {
		t.Fatal("sub-microsecond expiry accepted")
	}
	if n, err := c.Increment(ctx, "k", time.Minute); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	var expires time.Time
	if err := db.QueryRow(ctx, "SELECT expires_at FROM grail_cache.counters").Scan(&expires); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, err := c.Increment(ctx, "k", time.Hour); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	var n int
	var after time.Time
	if err := db.QueryRow(ctx, "SELECT value,expires_at FROM grail_cache.counters").Scan(&n, &after); err != nil || n != 21 || !expires.Equal(after) {
		t.Fatal(n, after, err)
	}
	if _, err := db.Exec(ctx, `UPDATE grail_cache.counters SET expires_at=now();
 INSERT INTO grail_cache.counters SELECT int4send(i),1,now() FROM generate_series(1,10) i`); err != nil {
		t.Fatal(err)
	}
	if n, err := c.Increment(ctx, "k", time.Minute); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if err := db.QueryRow(ctx, "SELECT count(*) FROM grail_cache.counters").Scan(&n); err != nil || n != 3 {
		t.Fatal(n, err)
	}
}

func TestFetchRejectsTransactionalLease(t *testing.T) {
	db := testdb.Postgres(t, cache.Migrations())
	tx, err := db.Begin(t.Context())
	check(t, err)
	defer func() { check(t, tx.Rollback(t.Context())) }()
	_, err = (cache.Store{DB: pg.Wrap(tx)}).Fetch(t.Context(), "key", cache.FetchOptions{}, func(context.Context) ([]byte, error) {
		t.Fatal("loader ran while transaction held the lease")
		return nil, nil
	})
	if err == nil {
		t.Fatal("accepted a transaction for refresh")
	}
}
