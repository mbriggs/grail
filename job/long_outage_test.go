package job

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
)

// fakeProcesses registers processes without a database, unless refuse says otherwise.
type fakeProcesses struct {
	processStore
	refuse  func(name string) error
	cleanup time.Duration
}

func (fakeProcesses) sqlite() bool { return true }
func (f fakeProcesses) remove(context.Context, *registration) error {
	time.Sleep(f.cleanup)
	return nil
}
func (f fakeProcesses) reap(context.Context, string, string, int) error {
	time.Sleep(f.cleanup)
	return nil
}
func (fakeProcesses) renew(context.Context, *registration, time.Duration) error { return nil }
func (f fakeProcesses) registerOne(_ context.Context, _ Supervisor, p Process, group, _ string) (*registration, error) {
	if f.refuse != nil {
		if err := f.refuse(p.name); err != nil {
			return nil, err
		}
	}
	return &registration{last: time.Now(), name: p.name, group: group}, nil
}

func testSupervisor(t *testing.T, delay time.Duration) Supervisor {
	t.Helper()
	s := Supervisor{RestartDelay: delay, OnError: func(error) {}}
	_, err := s.configure([]Process{Worker{Queues: []Poll{func(context.Context) (bool, error) { return false, nil }}}.Process("any")})
	check(t, err)
	return s
}

// A process that can't register tries less and less often, and soon again after it has run.
func TestRegistrationWaits(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		start := time.Now()
		var tries []time.Duration
		db := fakeProcesses{refuse: func(string) error {
			tries = append(tries, time.Since(start))
			if len(tries) == 6 || len(tries) == 8 {
				return nil
			}
			return errors.New("no database")
		}}
		runs := 0
		p := Process{name: "one", serve: func(ctx context.Context, _ processStore) error {
			if runs++; runs == 2 {
				stop()
			}
			time.Sleep(time.Minute)
			return ErrRegistrationLost
		}}
		testSupervisor(t, 0).supervise(ctx, db, p, "group", "host", nil)
		want := []time.Duration{1e9, 3e9, 7e9, 12e9, 17e9, 22e9, 83e9, 85e9}
		if !slices.Equal(tries, want) {
			t.Errorf("tries at %v, want %v", tries, want)
		}
	})
}

// A process that keeps crashing waits longer too, but doesn't hold up the one beside it.
func TestCrashLoopWaits(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		start := time.Now()
		var crashes, steady []time.Duration
		s := testSupervisor(t, 0)
		var wg sync.WaitGroup
		wg.Go(func() {
			s.supervise(ctx, fakeProcesses{}, Process{name: "crashing", serve: func(context.Context, processStore) error {
				crashes = append(crashes, time.Since(start))
				panic("no")
			}}, "group", "host", &registration{last: start})
		})
		wg.Go(func() {
			s.supervise(ctx, fakeProcesses{}, Process{name: "steady", serve: func(context.Context, processStore) error {
				steady = append(steady, time.Since(start))
				time.Sleep(6 * time.Second)
				return errors.New("once in a while")
			}}, "group", "host", &registration{last: start})
		})
		time.Sleep(18 * time.Second)
		// Stopping during the longest wait starts nothing.
		stop()
		synctest.Wait()
		if want := []time.Duration{0, 1e9, 3e9, 7e9, 12e9, 17e9}; !slices.Equal(crashes, want) {
			t.Errorf("crashed at %v, want %v", crashes, want)
		}
		if want := []time.Duration{0, 7e9, 14e9}; !slices.Equal(steady, want) {
			t.Errorf("steady at %v, want %v", steady, want)
		}
		wg.Wait()
		if time.Since(start) > 20*time.Second {
			t.Error("the stop took", time.Since(start)-18*time.Second)
		}
	})
}

// Cleaning up after a crash on a slow database isn't running.
func TestCrashLoopWithSlowCleanup(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithTimeout(t.Context(), 40*time.Second)
		defer stop()
		start := time.Now()
		var crashes []time.Duration
		testSupervisor(t, 0).supervise(ctx, fakeProcesses{cleanup: 5 * time.Second}, Process{name: "one", serve: func(context.Context, processStore) error {
			crashes = append(crashes, time.Since(start))
			return errors.New("no")
		}}, "group", "host", &registration{last: start})
		if want := []time.Duration{0, 6e9, 13e9, 22e9, 32e9}; !slices.Equal(crashes, want) {
			t.Errorf("crashed at %v, want %v", crashes, want)
		}
	})
}

// Cut off for longer than its registration lasts, a whole runtime registers again and runs
// the job that is waiting.
func TestRuntimeAfterLongOutage(t *testing.T) {
	t.Parallel()
	for name, cut := range map[string]func(*testcases.Proxy){"refused": (*testcases.Proxy).Drop, "silent": (*testcases.Proxy).Freeze} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			const lane Queue[int] = "lane"
			// A busy machine needs these. If a call gives up after the database has done it, its
			// job stays claimed for minutes.
			const lasts, call = 4 * time.Second, 3 * time.Second
			db, pool, _, proxy := silentQueueWithin(t, 10, 2*time.Second)
			ran := make(chan int, 10)
			lost := make(chan struct{}, 10)
			r := Runtime{
				Handlers: []Handler{lane.Handle(func(_ context.Context, _ int64, n int) error { ran <- n; return nil })},
				Supervisor: Supervisor{Heartbeat: 200 * time.Millisecond, Timeout: lasts, RestartDelay: 200 * time.Millisecond, OnError: func(err error) {
					if errors.Is(err, ErrRegistrationLost) {
						lost <- struct{}{}
					}
				}},
				// A finished job whose save got no reply is tried again for as long as Grace.
				Worker:     Worker{Interval: 20 * time.Millisecond, Concurrency: 3, Grace: lasts, OnError: func(error) {}},
				Dispatcher: Dispatcher{Interval: 20 * time.Millisecond, OnError: func(error) {}},
			}
			ctx, stop := context.WithCancel(shortLimits(t, call, lasts))
			defer stop()
			done := make(chan error, 1)
			go func() { done <- r.Run(ctx, pool) }()
			receive := func(want int) {
				t.Helper()
				select {
				case n := <-ran:
					if n != want {
						t.Fatalf("ran %d, want %d", n, want)
					}
				case <-time.After(time.Minute):
					t.Fatalf("job %d didn't run", want)
				}
			}
			enqueueOne(t, db, lane, 1)
			receive(1)
			waitUntilSaved(t, db, lane)

			cut(proxy)
			for range 2 {
				select {
				case <-lost:
				case <-time.After(20 * time.Second):
					t.Fatal("a process kept its registration")
				}
			}
			enqueueOne(t, db, lane, 2)
			time.Sleep(lasts + time.Second) // Some failed registrations, so that the waits have grown.
			healed := time.Now()
			proxy.Heal()
			receive(2)
			// A registration may be under way for as long as it can take, and the longest wait may
			// follow. The rest is for a busy machine.
			if took := time.Since(healed); took > lasts+maxBackoff+20*time.Second {
				t.Errorf("the job waited %v", took)
			}
			waitUntilSaved(t, db, lane)
			checkOneProcessEach(t, db)
			stop()
			check(t, <-done)
			if len(ran) != 0 {
				t.Error("a job ran again")
			}
		})
	}
}

func checkOneProcessEach(t *testing.T, db record.DB) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		rows, err := jobadmin.Processes(t.Context(), db)
		check(t, err)
		live := map[string]int{}
		for _, row := range rows {
			if !row.Expired {
				live[row.Name]++
			}
		}
		if len(live) == 2 && live["worker"] == 1 && live["dispatcher"] == 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("processes: %+v", rows)
		}
	}
}
