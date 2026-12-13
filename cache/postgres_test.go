package cache_test

import (
	"sync"
	"testing"
	"time"

	"grail/cache"
	"grail/internal/testdb"
)

func TestCounterWindow(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cache.Migrations())
	ctx := t.Context()
	c := cache.Postgres{DB: db}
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
