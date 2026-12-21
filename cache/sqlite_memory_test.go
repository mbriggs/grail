package cache_test

import (
	"context"
	"errors"
	"testing"

	"github.com/mbriggs/grail/cache"
	_ "modernc.org/sqlite"
)

func TestPrivateConnections(t *testing.T) {
	ctx := t.Context()
	first, err := cache.OpenSQLiteMemory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := first.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	second, err := cache.OpenSQLiteMemory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := second.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	a := cache.Typed(first, cache.Text[string]{})
	b := cache.Typed(second, cache.Text[string]{})
	if err := a.Set(ctx, "key", "first", 0); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := b.Get(ctx, "key"); ok || err != nil {
		t.Fatal(ok, err)
	}
	if v, ok, err := a.Get(ctx, "key"); !ok || err != nil || v != "first" {
		t.Fatal(v, ok, err)
	}
	if cachePool(t, first).Stats().MaxOpenConnections != 1 {
		t.Fatal("memory store must use one connection")
	}
}

func TestCanceledOpen(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	store, err := cache.OpenSQLiteMemory(ctx)
	if !errors.Is(err, context.Canceled) || store.DB != nil {
		t.Fatal(store, err)
	}
}
