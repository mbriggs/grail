package cable_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/cable"
)

type recorder struct {
	failure        error
	start, release chan struct{}
	batches        [][]cable.Broadcast
	trims          atomic.Int64
}

func (r *recorder) BroadcastBatch(ctx context.Context, b []cable.Broadcast) error {
	if len(r.batches) == 0 && r.start != nil {
		close(r.start)
		select {
		case <-r.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	r.batches = append(r.batches, b)
	return r.failure
}
func (r *recorder) Trim(ctx context.Context, before time.Time, n int) (int64, error) {
	r.trims.Add(int64(n))
	return int64(n), nil
}

func TestBatchedWriter(t *testing.T) {
	rec := new(recorder)
	w, err := cable.NewWriter(rec, cable.WriterOptions{BatchSize: 2, Delay: time.Hour, Retention: time.Hour, TrimBatch: 2})
	check(t, err)
	var group sync.WaitGroup
	for i := range byte(5) {
		group.Go(func() {
			data := []byte{i}
			if err := w.Enqueue("room", data); err != nil {
				t.Error(err)
			}
			data[0] = 99
		})
	}
	group.Wait()
	check(t, w.Close(t.Context()))
	if len(rec.batches) != 3 || len(rec.batches[0]) != 2 || len(rec.batches[1]) != 2 || len(rec.batches[2]) != 1 || rec.trims.Load() != 10 {
		t.Fatal(rec.batches, rec.trims.Load())
	}
	seen := map[byte]bool{}
	for _, batch := range rec.batches {
		for _, item := range batch {
			seen[item.Payload[0]] = true
		}
	}
	if len(seen) != 5 || seen[99] {
		t.Fatal(seen)
	}
	if !errors.Is(w.Enqueue("room", nil), cable.ErrStopped) {
		t.Fatal("accepted after shutdown")
	}
}

func TestWriterBackpressureAndFailure(t *testing.T) {
	boom := errors.New("write failure")
	rec := &recorder{start: make(chan struct{}), release: make(chan struct{}), failure: boom}
	var failures atomic.Int64
	w, err := cable.NewWriter(rec, cable.WriterOptions{BatchSize: 1, QueueSize: 1, OnError: func(err error) {
		if !errors.Is(err, boom) {
			t.Error(err)
		}
		failures.Add(1)
	}})
	check(t, err)
	check(t, w.Enqueue("a", nil))
	select {
	case <-rec.start:
	case <-time.After(2 * time.Second):
		t.Fatal("writer did not start")
	}
	check(t, w.Enqueue("b", nil))
	if !errors.Is(w.Enqueue("c", nil), cable.ErrFull) {
		t.Fatal("exceeded bound")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(w.Close(ctx), context.Canceled) {
		t.Fatal("failed to cancel wait")
	}
	close(rec.release)
	if !errors.Is(w.Close(t.Context()), boom) || failures.Load() != 2 {
		t.Fatal("did not report errors")
	}
}

type stalledTrim struct {
	started chan struct{}
	recorder
}

func (s *stalledTrim) Trim(ctx context.Context, _ time.Time, _ int) (int64, error) {
	if s.trims.Add(1) == 1 {
		close(s.started)
	}
	<-ctx.Done()
	return 0, ctx.Err()
}

func TestWriterTrimShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &stalledTrim{started: make(chan struct{})}
		w, err := cable.NewWriter(store, cable.WriterOptions{BatchSize: 1, Retention: time.Hour, TrimBatch: 1, Timeout: time.Second})
		check(t, err)
		check(t, w.Enqueue("room", nil))
		<-store.started
		for range 50 {
			check(t, w.Enqueue("room", nil))
		}
		start := time.Now()
		if err := w.Close(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("trim error: %v", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second || len(store.batches) != 51 || store.trims.Load() != 1 {
			t.Fatalf("shutdown took %v for %d batches, %d stalled trims", elapsed, len(store.batches), store.trims.Load())
		}
	})
}

type stalledWrites struct{ recorder }

func (*stalledWrites) BroadcastBatch(ctx context.Context, _ []cable.Broadcast) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestShutdownSharesOneWriteDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, err := cable.NewWriter(&stalledWrites{}, cable.WriterOptions{BatchSize: 1, Timeout: time.Second})
		check(t, err)
		for range 50 {
			check(t, w.Enqueue("room", nil))
		}
		start := time.Now()
		if err := w.Close(t.Context()); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second {
			t.Fatal(err, time.Since(start))
		}
	})
}

type blockedStore struct {
	flush, trim chan struct{}
	writes      int
}

func (s *blockedStore) BroadcastBatch(ctx context.Context, _ []cable.Broadcast) error {
	s.writes++
	if s.writes == 1 {
		return nil
	}
	close(s.flush)
	<-ctx.Done()
	return ctx.Err()
}

func (s *blockedStore) Trim(ctx context.Context, _ time.Time, _ int) (int64, error) {
	close(s.trim)
	<-ctx.Done()
	return 0, ctx.Err()
}

func TestCanceledWaitDoesNotRestartDrainBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &blockedStore{flush: make(chan struct{}), trim: make(chan struct{})}
		var failed atomic.Int64
		w, err := cable.NewWriter(s, cable.WriterOptions{
			BatchSize: 1, Retention: time.Hour, TrimBatch: 2, Timeout: time.Second,
			OnError: func(err error) {
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Error(err)
				}
				failed.Add(1)
			},
		})
		check(t, err)
		for range 3 {
			check(t, w.Enqueue("room", nil))
		}
		<-s.trim
		<-s.flush
		start := time.Now()
		short, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		defer cancel()
		if err := w.Close(short); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed != time.Millisecond {
			t.Fatal(elapsed)
		}
		if err := w.Close(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		// One failed trim, one blocked write, and one admitted write whose
		// deadline elapsed before it reached the store.
		if time.Since(start) != time.Second || s.writes != 2 || failed.Load() != 3 {
			t.Fatalf("drain %v, writes %d, errors %d", time.Since(start), s.writes, failed.Load())
		}
	})
}
