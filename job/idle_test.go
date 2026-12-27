package job

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/record"
)

// while runs a worker on fake time, and stops it.
func while(t *testing.T, w Worker, run func()) {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	synctest.Wait()
	run()
	stop()
	if err := <-done; err != nil {
		t.Error(err)
	}
}

func TestOneIdlePoller(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var polls atomic.Int32
		idle := func(context.Context) (bool, error) { polls.Add(1); return false, nil }
		while(t, Worker{Queues: []Poll{idle, idle}, Concurrency: 7, Interval: 100 * time.Millisecond}, func() {
			if got := polls.Swap(0); got != 14 {
				t.Errorf("each goroutine looks once at the start: %d polls", got)
			}
			time.Sleep(10*time.Second + time.Millisecond)
			synctest.Wait()
			if got := polls.Load(); got != 200 {
				t.Errorf("want one look at both queues every interval, got %d polls in 10 seconds", got)
			}
		})
	})
}

// A burst fills every goroutine at the next look. Only a claim can do that, since the
// jobs themselves take longer than many intervals.
func TestBurstWakesIdlePollers(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		tell bool
		last time.Duration
	}{
		"claims":      {true, 0},
		"custom poll": {false, 6 * 100 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				var waiting atomic.Int32
				started := make(chan time.Time, 10)
				poll := func(ctx context.Context) (bool, error) {
					if waiting.Add(-1) < 0 {
						waiting.Add(1)
						return false, nil
					}
					if test.tell {
						claimed(ctx)
					}
					started <- time.Now()
					time.Sleep(time.Minute)
					return true, nil
				}
				while(t, Worker{Queues: []Poll{poll}, Concurrency: 7, Interval: 100 * time.Millisecond, Grace: time.Hour}, func() {
					time.Sleep(time.Second + time.Millisecond)
					put := time.Now()
					waiting.Store(8)
					first := <-started
					if wait := first.Sub(put); wait > 100*time.Millisecond {
						t.Errorf("the first job waited %v", wait)
					}
					for range 5 {
						<-started
					}
					if spread := (<-started).Sub(first); spread != test.last {
						t.Errorf("the seventh job started %v after the first, want %v", spread, test.last)
					}
					// One job more than there are goroutines starts as soon as one is free.
					if wait := (<-started).Sub(first); wait != time.Minute {
						t.Errorf("the eighth job started after %v", wait)
					}
				})
			})
		})
	}
}

// Waking the goroutine that waits for the interval doesn't put off the next look, and a
// goroutine that goes from job to job doesn't wake the others for each one.
func TestWakeKeepsTheNextLook(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		// One job at a time, and the next is there when it ends.
		var busy atomic.Bool
		var jobs, looks atomic.Int32
		poll := func(ctx context.Context) (bool, error) {
			looks.Add(1)
			if !busy.CompareAndSwap(false, true) {
				return false, nil
			}
			defer busy.Store(false)
			jobs.Add(1)
			claimed(ctx)
			time.Sleep(time.Millisecond)
			return true, nil
		}
		while(t, Worker{Queues: []Poll{poll}, Concurrency: 4, Interval: 100 * time.Millisecond}, func() {
			time.Sleep(time.Second)
			// Beside the jobs there are the looks of the others, once each at the start and
			// then one every interval. A few more follow when another one gets the job.
			if jobs, extra := jobs.Load(), looks.Load()-jobs.Load(); jobs < 900 || extra > 50 {
				t.Errorf("%d looks found nothing beside %d jobs", extra, jobs)
			}
		})
		i, start := newIdlers(100*time.Millisecond), time.Now()
		go func() { time.Sleep(90 * time.Millisecond); i.wake() }()
		if !i.wait(t.Context(), false) || time.Since(start) != 90*time.Millisecond {
			t.Errorf("woken after %v", time.Since(start))
		}
		if !i.wait(t.Context(), false) || time.Since(start) != 100*time.Millisecond {
			t.Errorf("the next look came after %v", time.Since(start))
		}
	})
}

// Grail's own polls beside the queues tell the worker about their work as well, so that a
// slow one doesn't keep the others from the jobs.
func TestMaintenanceWakesPollers(t *testing.T) {
	t.Parallel()
	told := 0
	poll := MaintenancePoll(func(ctx context.Context) (int64, bool, error) {
		if told != 1 {
			t.Errorf("told %d times before the sweep", told)
		}
		claimed(ctx)
		return 0, false, nil
	})
	ctx := context.WithValue(t.Context(), claimedKey{}, func() { told++ })
	for range 2 {
		if _, err := poll(ctx); err != nil || told != 1 {
			t.Errorf("told %d times, %v", told, err)
		}
	}
}

// A job whose claim is rolled back is there again at once. It has to wait all the same.
func TestFailedClaimWaits(t *testing.T) {
	t.Parallel()
	for _, slots := range []int32{1, 7} {
		synctest.Test(t, func(t *testing.T) {
			var polls atomic.Int32
			poll := func(ctx context.Context) (bool, error) {
				polls.Add(1)
				claimed(ctx)
				return false, errors.New("the commit was refused")
			}
			while(t, Worker{Queues: []Poll{poll}, Concurrency: int(slots), Interval: 100 * time.Millisecond, OnError: func(error) {}}, func() {
				time.Sleep(time.Second + time.Millisecond)
				synctest.Wait()
				if got := polls.Load(); got != 11*slots {
					t.Errorf("%d goroutines polled %d times in a second, want once each at the start and every interval", slots, got)
				}
			})
		})
	}
}

// Both engines tell the worker about a claim before the handler runs.
func TestClaimsWakePollers(t *testing.T) {
	t.Parallel()
	const nested, spare Queue[string] = "nested", "spare"
	eachEngine(t, func(t *testing.T, _ engine, db record.DB) {
		told := 0
		ctx := context.WithValue(t.Context(), claimedKey{}, func() { told++ })
		var seen int
		for name, handler := range map[string]Handler{
			// What a job polls itself says nothing about its worker's queues.
			"outside": lanes.Handle(func(ctx context.Context, _ int64, _ string) error {
				seen = told
				if err := nested.Submit(ctx, db, "child"); err != nil {
					return err
				}
				poll, err := nested.Handle(func(context.Context, int64, string) error { return nil }).Poll(db)
				if err != nil {
					return err
				}
				if worked, err := poll(ctx); !worked || err != nil {
					t.Error("child", worked, err)
				}
				return nil
			}),
			"transaction": lanes.HandleTx(func(context.Context, record.Tx, int64, string) error { seen = told; return nil }),
		} {
			selected, err := Select(db, nil, handler, spare.Handle(func(context.Context, int64, string) error { return nil }))
			check(t, err)
			alone, err := handler.Poll(db)
			check(t, err)
			for kind, poll := range map[string]Poll{"selected": selected, "alone": alone} {
				told, seen = 0, 0
				if worked, err := poll(ctx); worked || err != nil || told != 0 {
					t.Errorf("%s, %s: idle poll: %v, %v, told %d times", name, kind, worked, err, told)
				}
				check(t, lanes.Submit(ctx, db, name))
				if worked, err := poll(ctx); !worked || err != nil || seen != 1 || told != 1 {
					t.Errorf("%s, %s: %v, %v, told %d times before the job and %d in all", name, kind, worked, err, seen, told)
				}
			}
		}
	})
}

func TestBatchCallbacksWakePollers(t *testing.T) {
	t.Parallel()
	const done Queue[BatchResult] = "done"
	eachEngine(t, func(t *testing.T, _ engine, db record.DB) {
		told, before := 0, 0
		ctx := context.WithValue(t.Context(), claimedKey{}, func() { told++ })
		poll, err := BatchCallbacks(db, ForCallbacks(done.WithEnqueueHook(func(ctx context.Context, _ record.Tx, _ *Entry[BatchResult], next Next) error {
			before = told
			claimed(ctx)
			return next(ctx)
		})))
		check(t, err)
		worked, err := poll(ctx)
		if worked || err != nil || told != 0 {
			t.Errorf("idle poll: %v, %v, told %d times", worked, err, told)
		}
		_, err = StartBatch(ctx, db, BatchOptions{OnSuccess: BatchCallback{Queue: done, RequireProducer: true}}, nil)
		check(t, err)
		if worked, err = poll(ctx); !worked || err != nil || before != 1 || told != 1 {
			t.Errorf("%v, %v, told %d times before the producer and %d in all", worked, err, before, told)
		}
	})
}
