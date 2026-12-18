package main

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	campfire "github.com/mbriggs/grail/internal/campfirepg/web"
	"github.com/mbriggs/grail/web"
)

func TestSharedLimits(t *testing.T) {
	t.Parallel()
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

func TestInvitationBudget(t *testing.T) {
	t.Parallel()
	db := database(t)
	_, path := installed(t, db)
	b := newBrowser(campfire.Routes(db))
	expect(t, b.request(path, nil, nil), http.StatusOK, "")
	fields := signup()
	fields.Set("user[password]", "")
	for range 10 {
		expect(t, b.request(path, fields, nil), http.StatusFound, path)
	}
	data := signup()
	data.Set("user[email_address]", "guest@example.org")
	expect(t, b.request(path, data, nil), http.StatusTooManyRequests, "")
	expect(t, b.request(path, nil, nil), http.StatusOK, "")
	if n, err := chat.Users.Count(t.Context(), db); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestOversizedPasswordBeforeLookup(t *testing.T) {
	t.Parallel()
	// A nil handle makes accidental lookups observable without timing bcrypt.
	for _, password := range []string{strings.Repeat("x", 73), strings.Repeat("é", 37)} {
		if _, err := chat.SignIn(t.Context(), nil, "user@example.org", password, chat.Device{}); !errors.Is(err, chat.ErrUnauthorized) {
			t.Fatal(err)
		}
	}
}
