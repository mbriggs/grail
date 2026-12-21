package cache_test

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/cache/rails"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

// Hold the only connection between generating a value and publishing it.
// A relative TTL should survive the queue, while an absolute import deadline
// and maintenance cutoffs must account for the time already spent waiting.
func TestSQLiteDelayedWrites(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		store, reader := sqliteStores(t)
		ctx := t.Context()
		const ttl = time.Minute
		limits := map[string]cache.Limits{
			"ttl": {}, "age": {MaxAge: ttl}, "capacity": {MaxAge: ttl, MaxEntries: 10},
		}
		for name, limit := range limits {
			s := store
			s.Namespace = name
			var lifetime time.Duration
			if limit.MaxAge == 0 {
				lifetime = ttl
			}
			check(t, s.Set(ctx, "old", nil, lifetime))
		}
		var group sync.WaitGroup
		held := make(chan *sql.Conn, 1)
		group.Go(func() {
			defer close(held)
			_, err := store.Fetch(ctx, "fetch", cache.FetchOptions{TTL: ttl}, func(ctx context.Context) ([]byte, error) {
				conn, err := cachePool(t, store).Conn(ctx)
				held <- conn
				return []byte("fresh"), err
			})
			if err != nil {
				t.Error(err)
			}
		})
		conn := <-held
		if conn == nil {
			t.Fatal("loader failed to acquire the connection")
		}
		release := sync.OnceFunc(func() { check(t, conn.Close()) })
		defer release()
		for name, limit := range limits {
			group.Go(func() {
				s := store
				s.Namespace = name
				if n, err := s.Prune(ctx, limit, 1); err != nil || n != 1 {
					t.Errorf("%s prune: %d %v", name, n, err)
				}
			})
		}
		group.Go(func() {
			if err := store.Set(ctx, "set", []byte("fresh"), ttl); err != nil {
				t.Error(err)
			}
		})
		group.Go(func() {
			entry := rails.Entry{Payload: []byte("old"), ExpiresAt: time.Now().Add(ttl)}
			if ok, err := rails.Import(ctx, cache.Typed(store, cache.Bytes{}), "import", entry, nil); ok || err != nil {
				t.Errorf("imported expired value: %t %v", ok, err)
			}
		})
		synctest.Wait()
		if n := cachePool(t, store).Stats().WaitCount; n != 6 {
			t.Fatalf("queued %d writers, want 6", n)
		}
		time.Sleep(ttl)
		release()
		group.Wait()
		time.Sleep(ttl - time.Microsecond)
		for _, key := range []string{"set", "fetch"} {
			if v, ok, err := reader.Get(ctx, key); err != nil || !ok || string(v) != "fresh" {
				t.Errorf("%s: %q %t %v", key, v, ok, err)
			}
		}
		time.Sleep(time.Microsecond)
		if rows, err := reader.GetMulti(ctx, "set", "fetch"); err != nil || len(rows) != 0 {
			t.Fatal(rows, err)
		}
	})
}

// Every reader starts before expiry but takes its snapshot at or after
// the deadline. Holding the only connection makes that ordering explicit.
func TestSQLiteDelayedReads(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		store, _ := sqliteStores(t)
		ctx := t.Context()
		check(t, store.Set(ctx, "k", []byte("old"), time.Minute))
		check(t, store.WriteCounter(ctx, "k", 7, time.Minute))
		conn, err := cachePool(t, store).Conn(ctx)
		check(t, err)
		release := sync.OnceFunc(func() { check(t, conn.Close()) })
		defer release()
		var group sync.WaitGroup
		group.Go(func() {
			if v, hit, err := store.Get(ctx, "k"); err != nil || hit || v != nil {
				t.Errorf("Get: %q %t %v", v, hit, err)
			}
		})
		group.Go(func() {
			if hit, err := store.Exists(ctx, "k"); err != nil || hit {
				t.Errorf("Exists: %t %v", hit, err)
			}
		})
		group.Go(func() {
			if n, hit, err := store.ReadCounter(ctx, "k"); err != nil || hit || n != 0 {
				t.Errorf("counter: %d %t %v", n, hit, err)
			}
		})
		group.Go(func() {
			stats, err := store.Stats(ctx)
			s := stats["default"]
			if err != nil || s.Expired != 1 || s.OldestAge == nil || *s.OldestAge != time.Minute {
				t.Errorf("stats: %+v %v", s, err)
			}
		})
		group.Go(func() {
			if rows, err := store.GetMulti(ctx, "k"); err != nil || len(rows) != 0 {
				t.Errorf("GetMulti: %v %v", rows, err)
			}
		})
		group.Go(func() {
			if _, hit, err := store.Local().Get(ctx, "k"); err != nil || hit {
				t.Errorf("Local: %t %v", hit, err)
			}
		})
		group.Go(func() {
			v, err := store.Fetch(ctx, "k", cache.FetchOptions{SkipNil: true}, func(context.Context) ([]byte, error) {
				return nil, nil
			})
			if err != nil || v != nil {
				t.Errorf("Fetch: %q %v", v, err)
			}
		})
		synctest.Wait()
		if n := cachePool(t, store).Stats().WaitCount; n != 7 {
			t.Fatalf("queued %d readers, want 7", n)
		}
		time.Sleep(time.Minute)
		release()
		group.Wait()
	})
}

func TestSQLiteDelayedSetIfAbsent(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		store, reader := sqliteStores(t)
		ctx := t.Context()
		check(t, reader.WithVersion("old").Set(ctx, "key", []byte("old"), time.Minute))
		conn, err := cachePool(t, store).Conn(ctx)
		check(t, err)
		release := sync.OnceFunc(func() { check(t, conn.Close()) })
		defer release()
		done := make(chan struct{})
		var wrote bool
		var failure error
		go func() {
			defer close(done)
			wrote, failure = store.WithVersion("new").SetIfAbsent(ctx, "key", []byte("new"), time.Minute)
		}()
		synctest.Wait()
		if cachePool(t, store).Stats().WaitCount == 0 {
			t.Fatal("write did not wait for the pool")
		}
		time.Sleep(2 * time.Minute)
		release()
		<-done
		check(t, failure)
		if !wrote {
			t.Fatal("skipped expired entry")
		}
		if ok, err := reader.WithVersion("old").SetIfAbsent(ctx, "key", nil, 0); ok || err != nil {
			t.Fatal("overwrote live entry", ok, err)
		}
		time.Sleep(59 * time.Second)
		if v, hit, err := reader.WithVersion("new").Get(ctx, "key"); err != nil || !hit || string(v) != "new" {
			t.Fatal(v, hit, err)
		}
		time.Sleep(time.Second)
		if hit, err := reader.Exists(ctx, "key"); err != nil || hit {
			t.Fatal(hit, err)
		}
	})
}

func TestPostgresDelayedEntry(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cache.Migrations())
	for _, op := range []string{"conditional", "fetch"} {
		t.Run(op, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			conn, err := db.Acquire(ctx)
			check(t, err)
			defer conn.Release()
			tx, err := db.Begin(ctx)
			check(t, err)
			defer testdb.Rollback(t, tx)
			check(t, (cache.Store{DB: pg.Wrap(tx), Namespace: op}).Set(ctx, "key", []byte("old"), time.Hour))
			pid := conn.Conn().PgConn().PID()
			store := cache.Store{DB: pg.Wrap(conn), Namespace: op}.WithVersion("new")
			const ttl = time.Minute
			var failure error
			var waited bool
			done := make(chan struct{})
			defer func() { cancel(); <-done }()
			go func() {
				defer close(done)
				if op == "conditional" {
					var wrote bool
					wrote, failure = store.SetIfAbsent(ctx, "key", []byte("new"), ttl)
					if !wrote && failure == nil {
						failure = errors.New("skipped expired entry")
					}
					return
				}
				observed := cache.WithObserver(ctx, func(_ context.Context, e cache.Event) {
					waited = waited || e.Kind == cache.LeaseWait
				})
				_, failure = store.Fetch(observed, "key", cache.FetchOptions{TTL: ttl}, func(context.Context) ([]byte, error) {
					return []byte("new"), nil
				})
			}()
			testdb.WaitForBlock(t, ctx, tx, pid, done)
			var cutoff time.Time
			check(t, tx.QueryRow(ctx, "UPDATE grail_cache.entries SET expires_at=clock_timestamp() WHERE namespace=$1 RETURNING expires_at", op).Scan(&cutoff))
			check(t, tx.Commit(ctx))
			<-done
			check(t, failure)
			if waited {
				t.Fatal("lost first claim without a live value or lease")
			}
			var until time.Time
			check(t, db.QueryRow(ctx, "SELECT expires_at FROM grail_cache.entries WHERE namespace=$1", op).Scan(&until))
			if until.Before(cutoff.Add(ttl)) {
				t.Fatal("short window", until.Sub(cutoff))
			}
			if ok, err := store.WithVersion("old").SetIfAbsent(ctx, "key", nil, 0); err != nil || ok {
				t.Fatal("overwrote live entry", ok, err)
			}
			if v, ok, err := store.Get(ctx, "key"); err != nil || !ok || string(v) != "new" {
				t.Fatal(v, ok, err)
			}
		})
	}
}

// A single occupied pool slot delays the write without advancing a real
// clock. A second pool can try to take over as soon as the loader starts.
func TestSQLiteDelayedLease(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		store, other := sqliteStores(t)
		ctx := t.Context()
		conn, err := cachePool(t, store).Conn(ctx)
		check(t, err)
		release := sync.OnceFunc(func() { check(t, conn.Close()) })
		defer release()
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
		if cachePool(t, store).Stats().WaitCount == 0 {
			t.Fatal("claim did not wait for the pool")
		}
		time.Sleep(2 * time.Minute)
		release()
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
			defer testdb.Rollback(t, tx)
			check(t, (cache.Store{DB: pg.Wrap(tx), Namespace: outcome}).Set(ctx, "key", nil, 0))
			const lease = 50 * time.Millisecond
			waiter := cache.Store{DB: pg.Wrap(conn), Namespace: outcome}
			var until time.Time
			pid := conn.Conn().PgConn().PID()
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
			testdb.WaitForBlock(t, ctx, tx, pid, done)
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
	pool := testdb.Postgres(t, cache.Migrations())
	// Bound the claim and replacement independently of database setup.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	db := &observedQueries{DB: pool}
	store := cache.Store{DB: pg.Wrap(db)}
	other := cache.Store{DB: pg.Wrap(pool)}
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

// The batch already owns a connection. Only the other pool's WAL writer
// stands between it and the first insert. Compare stored deadlines to the
// instant before unlock, independent of how long the writer takes to resume.
func TestSQLiteBatchWriterWait(t *testing.T) {
	t.Parallel()
	for _, versioned := range []bool{false, true} {
		name := "SetMulti"
		if versioned {
			name = "SetVersions"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			holder, store := sqliteStores(t)
			tx, err := cachePool(t, holder).BeginTx(ctx, nil)
			check(t, err)
			defer testcases.Rollback(t, tx)
			_, err = tx.ExecContext(ctx, "DELETE FROM grail_cache_entries")
			check(t, err)
			const ttl = time.Minute
			done := make(chan error, 1)
			go func() {
				if versioned {
					done <- store.SetVersions(ctx, map[string]cache.Versioned[[]byte]{"a": {Version: "1"}, "b": {Version: "2"}}, ttl)
				} else {
					done <- store.SetMulti(ctx, map[string][]byte{"a": nil, "b": nil}, ttl)
				}
			}()
			for cachePool(t, store).Stats().InUse == 0 {
				select {
				case err := <-done:
					t.Fatalf("batch finished before unlock: %v", err)
				case <-time.After(time.Millisecond):
				}
			}
			select {
			case err := <-done:
				t.Fatalf("batch finished before unlock: %v", err)
			case <-time.After(20 * time.Millisecond):
			}
			release := time.Now().UnixMicro()
			check(t, tx.Commit())
			check(t, <-done)
			var count int
			var first, last int64
			check(t, cachePool(t, holder).QueryRowContext(ctx, "SELECT count(*),min(expires_at),max(expires_at) FROM grail_cache_entries").Scan(&count, &first, &last))
			if count != 2 || first != last || first-release < ttl.Microseconds() {
				t.Fatalf("%d rows, remaining TTL at unlock %d..%d µs, want one deadline at least %s away", count, first-release, last-release, ttl)
			}
		})
	}
}
