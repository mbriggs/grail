package storage_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"math"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/storage"
	"golang.org/x/sync/semaphore"
)

func TestDiskStore(t *testing.T) {
	disk, key := newDisk(t)
	checkStore(t, disk, key)
	if ok, err := disk.Put(t.Context(), key, []byte("retry")); ok || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("resurrected reservation: %t %v", ok, err)
	}
}

func checkStore(t *testing.T, store storage.Store, key string) {
	t.Helper()
	ctx := t.Context()
	if !store.Owns(key) {
		t.Fatalf("rejected own key %q", key)
	}
	if _, err := store.Stat(ctx, key); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err := store.Put(ctx, key, nil); !errors.Is(err, storage.ErrInvalidUpload) {
		t.Fatal(err)
	}
	if created, err := store.Put(ctx, key, []byte("first")); !created || err != nil {
		t.Fatal(created, err)
	}
	if created, err := store.Put(ctx, key, []byte("second")); created || err != nil {
		t.Fatal(created, err)
	}
	if info, err := store.Stat(ctx, key); err != nil || info.Size != 5 {
		t.Fatal(info, err)
	}
	file, err := store.Open(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if pos, seekErr := file.Seek(1, io.SeekStart); seekErr != nil || pos != 1 {
		t.Error(pos, seekErr)
	}
	data, err := io.ReadAll(file)
	testcases.Close(t, file)
	if err != nil || string(data) != "irst" {
		t.Fatal(data, err)
	}
	for _, invalid := range []string{"", ".", "../" + key, "other-" + key, key + "/original", key + "\\original"} {
		checkRejected(t, ctx, store, invalid, fs.ErrInvalid)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	checkRejected(t, canceled, store, key, context.Canceled)
	for range 2 {
		if err := store.Remove(ctx, key); err != nil {
			t.Fatal(err)
		}
	}
	if f, err := store.Open(ctx, key); f != nil || !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(f, err)
	}
}

func checkRejected(t *testing.T, ctx context.Context, store storage.Store, key string, want error) {
	t.Helper()
	if store.Owns(key) != errors.Is(want, context.Canceled) {
		t.Fatal(key)
	}
	if _, err := store.Put(ctx, key, []byte("invalid")); !errors.Is(err, want) {
		t.Error(key, err)
	}
	if _, err := store.Stat(ctx, key); !errors.Is(err, want) {
		t.Error(key, err)
	}
	if f, err := store.Open(ctx, key); f != nil || !errors.Is(err, want) {
		t.Error(key, f, err)
	}
	if err := store.Remove(ctx, key); !errors.Is(err, want) {
		t.Error(key, err)
	}
}

func TestDiskVariant(t *testing.T) {
	ctx := t.Context()
	d, key := newDisk(t)
	if _, err := d.Put(ctx, key, []byte("source")); err != nil {
		t.Fatal(err)
	}
	budget := semaphore.NewWeighted(1)
	calls := 0
	v := storage.Variant{Name: "v2.png", Limit: 8, Workers: budget, Transform: func(data []byte) ([]byte, error) {
		calls++
		if string(data) != "source" || budget.TryAcquire(1) {
			t.Fatal("transform ran without a bounded source and worker")
		}
		if ok, err := d.Publish(key, "v2.png", strings.NewReader("winner"), 8, nil); !ok || err != nil {
			t.Fatal(ok, err)
		}
		return []byte("second"), nil
	}}
	for range 2 {
		if got, err := d.Variant(ctx, key, v); err != nil || string(got) != "winner" || calls != 1 {
			t.Fatal(got, calls, err)
		}
	}
	if !budget.TryAcquire(1) {
		t.Fatal("worker leaked")
	}
	defer budget.Release(1)
	v.Limit = 5
	if _, err := d.Variant(ctx, key, v); !errors.Is(err, storage.ErrInvalidUpload) {
		t.Fatal("oversized cached result", err)
	}
	v.Name, v.Workers = "v3.png", nil
	if _, err := d.Variant(ctx, key, v); !errors.Is(err, storage.ErrInvalidUpload) || calls != 1 {
		t.Fatal("oversized source", err)
	}
	v.Limit = 8
	v.Transform = func([]byte) ([]byte, error) { return []byte("oversized"), nil }
	if _, err := d.Variant(ctx, key, v); !errors.Is(err, storage.ErrInvalidUpload) {
		t.Fatal("oversized result", err)
	}
	for _, name := range []string{"", "original", "../v3.png", key} {
		v.Name = name
		if _, err := d.Variant(ctx, key, v); !errors.Is(err, fs.ErrInvalid) {
			t.Error(name, err)
		}
	}
	v.Name = "v4.png"
	v.Transform = func([]byte) ([]byte, error) { return []byte("late"), d.Remove(ctx, key) }
	if _, err := d.Variant(ctx, key, v); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("variant revived removed reservation", err)
	}
}

func TestVariantRetry(t *testing.T) {
	d, key := newDisk(t)
	ctx := t.Context()
	if _, err := d.Put(ctx, key, []byte("source")); err != nil {
		t.Fatal(err)
	}
	failed := errors.New("transform failed")
	work := semaphore.NewWeighted(1)
	v := storage.Variant{Name: "preview.png", Limit: 8, Workers: work}
	v.Transform = func([]byte) ([]byte, error) { return []byte("partial"), failed }
	if data, err := d.Variant(ctx, key, v); !errors.Is(err, failed) || data != nil {
		t.Fatal(data, err)
	}
	if !work.TryAcquire(1) {
		t.Fatal("failed transform kept the worker")
	}
	work.Release(1)
	request, cancel := context.WithCancel(ctx)
	defer cancel()
	v.Transform = func([]byte) ([]byte, error) { cancel(); return []byte("late"), nil }
	if data, err := d.Variant(request, key, v); !errors.Is(err, context.Canceled) || data != nil {
		t.Fatal(data, err)
	}
	if !work.TryAcquire(1) {
		t.Fatal("canceled transform kept the worker")
	}
	work.Release(1)
	v.Transform = func([]byte) ([]byte, error) { return []byte("retry"), nil }
	if data, err := d.Variant(ctx, key, v); err != nil || string(data) != "retry" {
		t.Fatal("failed attempt published a variant", data, err)
	}
	if _, err := d.Variant(request, key, v); !errors.Is(err, context.Canceled) {
		t.Fatal("cache hit ignored cancellation", err)
	}
	for _, limit := range []int64{-1, 0, math.MaxInt64} {
		v.Limit = limit
		if _, err := d.Variant(ctx, key, v); !errors.Is(err, fs.ErrInvalid) {
			t.Fatal(limit, err)
		}
	}
}

func TestVariantWorker(t *testing.T) {
	d, key := newDisk(t)
	if _, err := d.Put(t.Context(), key, []byte("original")); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		waiting, cancel := context.WithCancel(ctx)
		defer cancel()
		work := semaphore.NewWeighted(1)
		if err := work.Acquire(ctx, 1); err != nil {
			t.Fatal(err)
		}
		calls := 0
		v := storage.Variant{Name: "preview.png", Limit: 32, Workers: work, Transform: func(data []byte) ([]byte, error) {
			calls++
			return []byte("result"), nil
		}}
		for _, req := range []context.Context{ctx, ctx, waiting} {
			go func() {
				data, err := d.Variant(req, key, v)
				if req == waiting {
					if !errors.Is(err, context.Canceled) {
						t.Error(err)
					}
					return
				}
				if err != nil || string(data) != "result" {
					t.Error(data, err)
				}
			}()
		}
		synctest.Wait()
		cancel()
		synctest.Wait()
		if calls != 0 {
			t.Error("ignored worker limit")
		}
		work.Release(1)
		synctest.Wait()
		if calls != 1 {
			t.Fatalf("ran %d transforms", calls)
		}
	})
}
