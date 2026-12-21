package cache_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

type cachedCard struct {
	Title string
	Tags  []string
}

func TestPostgresValues(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cache.Migrations())
	raw := cache.Store{DB: pg.Wrap(db)}
	exerciseValues(t, raw.Local(), cache.Typed(raw, cache.JSON[cachedCard]{}))
}

func TestSQLiteValues(t *testing.T) {
	t.Parallel()
	a, b := sqliteStores(t)
	exerciseValues(t, b.Local(), cache.Typed(a, cache.JSON[cachedCard]{}))
}

func exerciseValues(t *testing.T, raw cache.Local, store cache.Values[cachedCard]) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	large := cachedCard{Title: strings.Repeat("x", 2048), Tags: []string{"tag"}}
	check(t, store.WithVersion("1").Set(ctx, "a", large, time.Hour))
	data, hit, err := raw.Get(ctx, "a")
	if err != nil || !hit || len(data) >= len(large.Title) {
		t.Fatal(len(data), hit, err)
	}
	local := cache.Typed(raw, cache.JSON[cachedCard]{})
	local.CompressThreshold = 0
	if v, ok, getErr := local.WithVersion("1").Get(ctx, "a"); getErr != nil || !ok || v.Title != large.Title {
		t.Fatal(ok, getErr)
	}
	expectMiss := func(key string) {
		t.Helper()
		if ok, existsErr := store.Exists(ctx, key); existsErr != nil || ok {
			t.Fatal(key, ok, existsErr)
		}
	}
	check(t, store.SetVersions(ctx, map[string]cache.Versioned[cachedCard]{
		"a": {Version: "2", Value: large}, "b": {Version: "", Value: cachedCard{Title: "B"}},
	}, 0))
	hits, err := store.GetVersions(ctx, map[string]string{"a": "1", "b": "", "c": "absent"})
	if err != nil || len(hits) != 1 || hits["b"].Title != "B" {
		t.Fatal(hits, err)
	}
	if ok, setIfAbsentErr := store.SetIfAbsent(ctx, "a", cachedCard{}, 0); setIfAbsentErr != nil || ok {
		t.Fatal(ok, setIfAbsentErr)
	}
	v, ok, err := local.WithVersion("2").Get(ctx, "a")
	if err != nil || !ok || !slices.Equal(v.Tags, large.Tags) {
		t.Fatal(ok, err)
	}
	v.Tags[0] = "changed"
	again, _, err := local.Get(ctx, "a")
	if err != nil || again.Tags[0] != "tag" {
		t.Fatal(again, err)
	}
	var calls []string
	load := func(ctx context.Context, k string) (cachedCard, error) {
		calls = append(calls, k)
		return cachedCard{Title: k}, nil
	}
	hits, err = store.FetchVersions(ctx, map[string]string{"a": "2", "b": "new"}, cache.FetchOptions{}, load)
	if err != nil || len(hits) != 2 || !slices.Equal(calls, []string{"b"}) {
		t.Fatal(calls, err)
	}
	calls = nil
	_, err = store.FetchMulti(ctx, []string{"c", "b", "c", "d"}, cache.FetchOptions{}, load)
	if err != nil || !slices.Equal(calls, []string{"c", "d"}) {
		t.Fatal(calls, err)
	}
	small := store
	small.MaxBytes = 64
	if setMultiErr := small.SetMulti(ctx, map[string]cachedCard{"x": {}, "y": large}, 0); !errors.Is(setMultiErr, cache.ErrTooLarge) {
		t.Fatal(setMultiErr)
	}
	expectMiss("x")
	var reported error
	small.OnDecodeError = func(err error) { reported = err }
	if _, hit, getErr := small.Get(ctx, "a"); getErr != nil || hit || !errors.Is(reported, cache.ErrTooLarge) {
		t.Fatal(hit, getErr, reported)
	}
	reported = nil
	if _, hit, getErr := small.WithVersion("different").Get(ctx, "a"); getErr != nil || hit || reported != nil {
		t.Fatal(hit, getErr, reported)
	}
	// Damaged values miss individually. Repair only after winning the lease.
	data[len(data)-1] ^= 1
	check(t, raw.Set(ctx, "a", data, 0))
	check(t, raw.Set(ctx, "empty", nil, 0))
	hits, err = store.GetMulti(ctx, "a", "b", "empty")
	if err != nil || len(hits) != 1 || hits["b"].Title != "b" {
		t.Fatal(hits, err)
	}
	hits, err = store.FetchMulti(ctx, []string{"empty", "a", "b"}, cache.FetchOptions{}, load)
	if err != nil || len(hits) != 3 || hits["a"].Title != "a" || hits["empty"].Title != "empty" {
		t.Fatal(hits, err)
	}
	if n, deleteMultiErr := store.DeleteMulti(ctx, "a", "empty"); deleteMultiErr != nil || n != 2 {
		t.Fatal(n, deleteMultiErr)
	}
	expectMiss("empty")

	check(t, raw.Set(ctx, "bad", []byte("broken"), 0))
	var runs atomic.Int32
	var wg sync.WaitGroup
	contending := simultaneousMisses(t, ctx)
	for range fetchers {
		wg.Go(func() {
			repaired, fetchErr := store.Fetch(contending, "bad", cache.FetchOptions{}, func(context.Context) (cachedCard, error) {
				runs.Add(1)
				return cachedCard{Title: "repaired"}, nil
			})
			if fetchErr != nil || repaired.Title != "repaired" {
				t.Error(repaired, fetchErr)
			}
		})
	}
	wg.Wait()
	if runs.Load() != 1 {
		t.Fatal(runs.Load())
	}

	// A newer value arrived after decode failed but before the repair claim.
	check(t, raw.Set(ctx, "changed", []byte("broken"), 0))
	local.OnDecodeError = func(error) { check(t, store.Set(ctx, "changed", cachedCard{Title: "winner"}, 0)) }
	v, err = local.Fetch(ctx, "changed", cache.FetchOptions{}, func(context.Context) (cachedCard, error) {
		return cachedCard{}, errors.New("replaced a competing write")
	})
	if err != nil || v.Title != "winner" {
		t.Fatal(v, err)
	}
	local.OnDecodeError = nil
	if v, ok, getErr := local.Get(ctx, "changed"); getErr != nil || !ok || v.Title != "winner" {
		t.Fatal(v, ok, getErr)
	}

	// A malformed stale payload must not escape while another loader owns it.
	check(t, raw.Set(ctx, "stale", []byte("broken"), 0))
	_, err = store.Fetch(ctx, "stale", cache.FetchOptions{}, func(ctx context.Context) (cachedCard, error) {
		short, stop := context.WithTimeout(ctx, 30*time.Millisecond)
		defer stop()
		_, fetchErr := store.Fetch(short, "stale", cache.FetchOptions{StaleFor: time.Hour}, func(context.Context) (cachedCard, error) { return cachedCard{}, errors.New("second loader") })
		if !errors.Is(fetchErr, context.DeadlineExceeded) {
			t.Fatal(fetchErr)
		}
		return large, nil
	})
	check(t, err)
}

type failingCompressor struct{ cache.Zlib }

func (failingCompressor) Compress([]byte) ([]byte, error) { return nil, io.ErrClosedPipe }

type numberCodec struct{}

func (numberCodec) Encode(v int) ([]byte, error) { return fmt.Appendf(nil, "#%d", v), nil }
func (numberCodec) Decode(data []byte) (int, error) {
	var n int
	_, err := fmt.Sscanf(string(data), "#%d", &n)
	return n, err
}

func TestTypedErrorsAndNil(t *testing.T) {
	t.Parallel()
	a, _ := sqliteStores(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	numbers := cache.Typed(a, numberCodec{})
	check(t, numbers.Set(ctx, "k", 42, 0))
	if n, ok, err := numbers.Get(ctx, "k"); n != 42 || !ok || err != nil {
		t.Fatal(n, ok, err)
	}
	numbers.CompressThreshold = 1
	numbers.Compressor = failingCompressor{}
	if err := numbers.Set(ctx, "k", 0, 0); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
	if n, ok, err := numbers.Get(ctx, "k"); n != 42 || !ok || err != nil {
		t.Fatal(n, ok, err)
	}
	floats := cache.Typed(a, cache.JSON[float64]{})
	_, err := floats.Fetch(ctx, "number", cache.FetchOptions{}, func(context.Context) (float64, error) { return math.NaN(), nil })
	if err == nil {
		t.Fatal("cached NaN")
	}
	n, err := floats.Fetch(ctx, "number", cache.FetchOptions{}, func(context.Context) (float64, error) { return 1, nil })
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	pointers := cache.Typed[*cachedCard](a, nil)
	load := func(context.Context) (*cachedCard, error) { return nil, nil }
	_, err = pointers.Fetch(ctx, "pointer", cache.FetchOptions{SkipNil: true}, load)
	check(t, err)
	if ok, existsErr := a.Exists(ctx, "pointer"); ok || existsErr != nil {
		t.Fatal(ok, existsErr)
	}
	_, err = pointers.Fetch(ctx, "pointer", cache.FetchOptions{}, load)
	check(t, err)
	if v, ok, err := pointers.Get(ctx, "pointer"); v != nil || !ok || err != nil {
		t.Fatal(v, ok, err)
	}
}

const fetchers = 12

// Release contenders only after every caller observed the same miss.
// The read event runs after the database connection has been released.
func simultaneousMisses(t *testing.T, ctx context.Context) context.Context {
	var reads atomic.Int32
	ready := make(chan struct{})
	return cache.WithObserver(ctx, func(ctx context.Context, e cache.Event) {
		if e.Kind != cache.Read || e.During != cache.Fetch {
			return
		}
		if e.Failed || e.Hits != 0 {
			t.Errorf("expected initial miss: %+v", e)
		}
		if reads.Add(1) == fetchers {
			close(ready)
		}
		select {
		case <-ready:
		case <-ctx.Done():
			t.Errorf("only %d callers reached the barrier", reads.Load())
		}
	})
}
