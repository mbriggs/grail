package main

import (
	"sync"
	"testing"
	"time"

	"grail/cache"
	"grail/web"
)

func TestSharedLimits(t *testing.T) {
	db := database(t)
	ctx := t.Context()
	limit := web.RateLimit{Scope: "signup", Max: 3, Within: time.Minute}
	var wg sync.WaitGroup
	passed := make(chan bool, 12)
	for range 12 {
		wg.Go(func() {
			ok, err := limit.Allow(ctx, cache.Postgres{DB: db}, "member")
			if err != nil {
				t.Error(err)
			}
			if ok {
				passed <- true
			}
		})
	}
	wg.Wait()
	if len(passed) != 3 {
		t.Fatalf("%d concurrent requests passed", len(passed))
	}
	var expiry time.Time
	check(t, db.QueryRow(ctx, "SELECT expires_at FROM grail_cache.counters").Scan(&expiry))
	store := cache.Postgres{DB: db}
	key := limit.CounterKey("member")
	if n, found, err := store.ReadCounter(ctx, key); err != nil || !found || n != 12 {
		t.Fatal(n, found, err)
	}
	limit.Within = time.Hour
	ok, err := limit.Allow(ctx, store, "member")
	check(t, err)
	var updated time.Time
	check(t, db.QueryRow(ctx, "SELECT expires_at FROM grail_cache.counters").Scan(&updated))
	if ok || !updated.Equal(expiry) {
		t.Fatal("limit renewed on hit")
	}
	_, err = db.Exec(ctx, "UPDATE grail_cache.counters SET expires_at=now()")
	check(t, err)
	ok, err = limit.Allow(ctx, store, "member")
	check(t, err)
	if !ok {
		t.Fatal("expired window did not reset")
	}
	check(t, store.WriteCounter(ctx, key, limit.Max, limit.Within))
	if ok, err := limit.Allow(ctx, store, "member"); err != nil || ok {
		t.Fatal(ok, err)
	}
	if removed, err := store.DeleteCounter(ctx, key); err != nil || !removed {
		t.Fatal(removed, err)
	}
	if ok, err := limit.Allow(ctx, store, "member"); err != nil || !ok {
		t.Fatal(ok, err)
	}
}
