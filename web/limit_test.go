package web_test

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/web"
)

func TestLocalRateLimit(t *testing.T) {
	c := cache.NewMemoryCounters(4096)
	l := web.RateLimit{Scope: "login", Max: 1}
	ctx := t.Context()
	for _, d := range []time.Duration{0, -1, time.Nanosecond} {
		l.Within = d
		if ok, err := l.Allow(ctx, c, "a"); err == nil || ok {
			t.Fatal(ok, err)
		}
	}
	l.Within = time.Minute
	for _, want := range []bool{true, false} {
		if ok, err := l.Allow(ctx, c, "a"); err != nil || ok != want {
			t.Fatal(ok, err)
		}
	}
	if n, found, err := c.ReadCounter(ctx, l.CounterKey("a")); err != nil || !found || n != 2 {
		t.Fatal(n, found, err)
	}
	l.Scope = "signup"
	if ok, err := l.Allow(ctx, c, "a"); err != nil || !ok {
		t.Fatal(ok, err)
	}
}

func TestLocalRateLimitExpiryPressure(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := cache.NewMemoryCounters(1024)
		login := web.RateLimit{Scope: "login", Max: 1, Within: time.Hour}
		burst := web.RateLimit{Scope: "burst", Max: 1, Within: time.Minute}
		allow := func(l web.RateLimit, key string, want bool) {
			t.Helper()
			if ok, err := l.Allow(t.Context(), c, key); err != nil || ok != want {
				t.Fatalf("%s %s allowed=%t want=%t err=%v", l.Scope, key, ok, want, err)
			}
		}
		allow(login, "a", true)
		for _, key := range []string{"b", "c", "d"} {
			allow(burst, key, true)
		}
		time.Sleep(time.Minute)
		allow(burst, "e", true)
		allow(login, "a", false)
	})
}
