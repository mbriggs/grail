package cache_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

type leaseStore interface {
	Fetch(context.Context, string, cache.FetchOptions, func(context.Context) ([]byte, error)) ([]byte, error)
	Get(context.Context, string) ([]byte, bool, error)
	Set(context.Context, string, []byte, time.Duration) error
}

// Reject only an extension of the same token. The preceding insert or
// takeover must have committed for the trigger to recognize a renewal.
func TestPostgresRenewalFailure(t *testing.T) {
	t.Parallel()
	pool := testdb.Postgres(t, cache.Migrations())
	ctx := t.Context()
	_, err := pool.Exec(ctx, `CREATE FUNCTION reject_renewal() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'renewal rejected'; END $$;
 CREATE TRIGGER reject_renewal BEFORE UPDATE OF refresh_until ON grail_cache.entries
 FOR EACH ROW WHEN (OLD.refresh_token=NEW.refresh_token) EXECUTE FUNCTION reject_renewal()`)
	check(t, err)
	db := &observedQueries{DB: pool}
	store := cache.Store{DB: pg.Wrap(db)}
	checkRenewal(t, store, func(fetch func() error) error {
		db.afterQuery = func() { time.Sleep(10 * time.Millisecond) }
		return fetch()
	}, func() int {
		var n int
		check(t, pool.QueryRow(ctx, "SELECT count(*) FROM grail_cache.entries WHERE refresh_token IS NOT NULL").Scan(&n))
		return n
	})
}

func TestSQLiteRenewalFailure(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		store, other := sqliteStores(t)
		ctx := t.Context()
		_, err := store.DB.Exec(ctx, `CREATE TRIGGER reject_renewal BEFORE UPDATE OF refresh_until ON grail_cache_entries
 WHEN OLD.refresh_token=NEW.refresh_token BEGIN SELECT RAISE(ABORT,'renewal rejected'); END`)
		check(t, err)
		checkRenewal(t, store, func(fetch func() error) error {
			conn, err := cachePool(t, store).Conn(ctx)
			check(t, err)
			done := make(chan error, 1)
			go func() { done <- fetch() }()
			synctest.Wait()
			time.Sleep(10 * time.Millisecond)
			check(t, conn.Close())
			return <-done
		}, func() int {
			var n int
			check(t, cachePool(t, other).QueryRowContext(ctx, "SELECT count(*) FROM grail_cache_entries WHERE refresh_token IS NOT NULL").Scan(&n))
			return n
		})
	})
}

func checkRenewal(t *testing.T, store leaseStore, delay func(func() error) error, tokens func() int) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, key := range []string{"cold", "warm"} {
		if key == "warm" {
			check(t, store.Set(ctx, key, []byte("old"), 0))
		}
		err := delay(func() error {
			_, err := store.Fetch(ctx, key, cache.FetchOptions{Force: true, Lease: 10 * time.Millisecond}, func(context.Context) ([]byte, error) {
				return nil, errors.New("ran loader after renewal failure")
			})
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "renewal rejected") {
			t.Fatal(key, err)
		}
		if n := tokens(); n != 0 {
			t.Errorf("%s: %d stranded lease(s)", key, n)
		}
		before, hit, err := store.Get(ctx, key)
		check(t, err)
		if hit != (key == "warm") || hit && string(before) != "old" {
			t.Fatal(key, hit, string(before))
		}
		next := cache.WithObserver(ctx, func(_ context.Context, event cache.Event) {
			if event.Kind == cache.LeaseWait {
				t.Errorf("%s: successor waited after failed renewal", key)
			}
		})
		_, err = store.Fetch(next, key, cache.FetchOptions{Force: true}, func(context.Context) ([]byte, error) { return []byte("new"), nil })
		check(t, err)
		after, hit, err := store.Get(ctx, key)
		if err != nil || !hit || string(after) != "new" {
			t.Fatal(key, hit, string(after), err)
		}
	}
}

// An old loader finishes with an error while a successor holds the
// lease. Its cleanup must leave the successor able to publish.
func TestLateLeaseRelease(t *testing.T) {
	t.Parallel()
	t.Run("postgres", func(t *testing.T) {
		db := testdb.Postgres(t, cache.Migrations())
		checkLateRelease(t, cache.Store{DB: pg.Wrap(db)}, func() {
			_, err := db.Exec(t.Context(), "UPDATE grail_cache.entries SET refresh_until=now() WHERE refresh_token IS NOT NULL")
			check(t, err)
		})
	})
	t.Run("sqlite", func(t *testing.T) {
		store, other := sqliteStores(t)
		checkLateRelease(t, store, func() {
			_, err := other.DB.Exec(t.Context(), "UPDATE grail_cache_entries SET refresh_until=0 WHERE refresh_token IS NOT NULL")
			check(t, err)
		})
	})
}

func checkLateRelease(t *testing.T, store leaseStore, expire func()) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, key := range []string{"cold", "warm"} {
		if key == "warm" {
			check(t, store.Set(ctx, key, []byte("old"), 0))
		}
		started, finish := make(chan struct{}), make(chan struct{})
		done := make(chan error, 1)
		failed := errors.New("old loader failed")
		opts := cache.FetchOptions{Force: true}
		go func() {
			_, err := store.Fetch(ctx, key, opts, func(ctx context.Context) ([]byte, error) {
				close(started)
				select {
				case <-finish:
					return nil, failed
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			})
			done <- err
		}()
		select {
		case <-started:
		case err := <-done:
			t.Fatal("first loader failed to start", err)
		}
		expire()
		_, err := store.Fetch(ctx, key, opts, func(context.Context) ([]byte, error) {
			close(finish)
			if err := <-done; !errors.Is(err, failed) {
				t.Fatalf("old loader: %v", err)
			}
			return []byte("successor"), nil
		})
		check(t, err)
		v, hit, err := store.Get(ctx, key)
		if err != nil || !hit || string(v) != "successor" {
			t.Fatal(key, string(v), hit, err)
		}
	}
}
