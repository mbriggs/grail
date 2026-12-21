package cache_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

type gzipFormat struct{}

func (gzipFormat) Compress(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(data); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
func (gzipFormat) Open(r io.Reader) (io.ReadCloser, error) { return gzip.NewReader(r) }

func TestRollingFormats(t *testing.T) {
	t.Parallel()
	t.Run("postgres", func(t *testing.T) {
		p := cache.Store{DB: pg.Wrap(testdb.Postgres(t, cache.Migrations()))}
		exerciseFormats(t, p.Local(), p.Local())
	})
	t.Run("sqlite", func(t *testing.T) {
		a, b := sqliteStores(t)
		exerciseFormats(t, a.Local(), b.Local())
	})
	t.Run("sharded", func(t *testing.T) {
		a, _ := sqliteStores(t)
		b, _ := sqliteStores(t)
		p, err := cache.NewSharded(map[string]cache.Store{"node1": a, "node2": b})
		check(t, err)
		exerciseFormats(t, p.Local(), p.Local())
	})
}

func exerciseFormats(t *testing.T, a, b cache.Local) {
	ctx := t.Context()
	old := cache.Typed[string](a, nil)
	next := cache.Typed(b, cache.Text[string]{})
	next.Compressor = gzipFormat{}
	forward, err := old.WithFormats(0, cache.Format[string]{ID: 127, Codec: cache.Text[string]{}, Compressor: gzipFormat{}})
	check(t, err)
	backward, err := next.WithFormats(127, cache.Format[string]{ID: 0})
	check(t, err)
	for _, encrypted := range []bool{false, true} {
		if encrypted {
			oldKey := bytes.Repeat([]byte{1}, 32)
			newKey := bytes.Repeat([]byte{2}, 32)
			before, err := cache.NewKeyring(newKey, oldKey)
			check(t, err)
			after, err := cache.NewKeyring(oldKey, newKey)
			check(t, err)
			old = old.Encrypted(before)
			forward = forward.Encrypted(before)
			backward = backward.Encrypted(after)
			old.CompressThreshold = 1024
			backward.CompressThreshold = 1024
		}
		large := strings.Repeat("grail", 1000)
		check(t, old.WithVersion("v").Set(ctx, "1", large, time.Hour))
		check(t, backward.WithVersion("v").Set(ctx, "3", large, time.Hour))
		check(t, forward.Set(ctx, "json", "\"ambiguous\"", 0))
		check(t, backward.Set(ctx, "text", "\"ambiguous\"", 0))
		a.Reset()
		b.Reset()
		want := map[string]string{"1": large, "3": large, "json": "\"ambiguous\"", "text": "\"ambiguous\""}
		versions := map[string]string{"1": "v", "3": "v", "json": "v", "text": "v"}
		original, err := a.GetVersions(ctx, versions)
		check(t, err)
		if len(original) != 4 || len(original["1"]) >= len(large) || len(original["3"]) >= len(large) {
			t.Fatal("missing or uncompressed entry")
		}
		for _, reader := range []cache.Values[string]{forward, backward} {
			hits, fetchVersionsErr := reader.FetchVersions(ctx, versions, cache.FetchOptions{}, func(context.Context, string) (string, error) { return "", errors.New("unexpected load") })
			if fetchVersionsErr != nil || !maps.Equal(hits, want) {
				t.Fatal("mixed read", len(hits), fetchVersionsErr)
			}
			if hit, existsErr := reader.WithVersion("wrong").Exists(ctx, "3"); existsErr != nil || hit {
				t.Fatal(hit, existsErr)
			}
			limited := reader
			limited.MaxBytes = 64
			var cause error
			limited.OnDecodeError = func(err error) { cause = err }
			for _, key := range []string{"1", "3"} {
				cause = nil
				if _, ok, getErr := limited.WithVersion("v").Get(ctx, key); getErr != nil || ok || !errors.Is(cause, cache.ErrTooLarge) {
					t.Fatal(key, ok, getErr, cause)
				}
			}
		}
		b.Reset()
		after, err := b.GetVersions(ctx, versions)
		check(t, err)
		if !maps.EqualFunc(original, after, bytes.Equal) {
			t.Fatal("reading changed stored data")
		}
		_, err = backward.Clear(ctx)
		check(t, err)
		a.Reset()
	}
}

func TestRetireFormat(t *testing.T) {
	t.Parallel()
	a, b := sqliteStores(t)
	ctx := t.Context()
	old := cache.Typed(a, cache.Text[string]{})
	check(t, old.Set(ctx, "old", "old text", 0))
	next, err := cache.Typed[string](b, nil).WithFormats(1)
	check(t, err)
	var cause error
	next.OnDecodeError = func(err error) { cause = err }
	if _, hit, getErr := next.Get(ctx, "old"); getErr != nil || hit || !errors.Is(cause, cache.ErrUnknownFormat) {
		t.Fatal(hit, getErr, cause)
	}
	value, err := next.Fetch(ctx, "old", cache.FetchOptions{}, func(context.Context) (string, error) { return "fresh", nil })
	if err != nil || value != "fresh" {
		t.Fatal(value, err)
	}
	if value, ok, err := next.Get(ctx, "old"); err != nil || !ok || value != "fresh" {
		t.Fatal(value, ok, err)
	}
	if ok, err := old.Exists(ctx, "old"); err != nil || ok {
		t.Fatal(ok, err)
	}
}
