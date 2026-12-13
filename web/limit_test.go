package web_test

import (
	"testing"
	"time"

	"grail/cache"
	"grail/web"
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
