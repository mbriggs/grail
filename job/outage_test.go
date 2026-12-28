package job

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
)

// An unreadable schedule is tried less and less often. The first success returns to the
// interval.
func TestSchedulerWaits(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		start := time.Now()
		var tries []time.Duration
		s := Scheduler{Interval: 250 * time.Millisecond}
		check(t, s.everyInterval(ctx, func() bool {
			tries = append(tries, time.Since(start))
			if len(tries) == 11 {
				stop()
			}
			return len(tries) > 7
		}))
		want := []time.Duration{0, 250e6, 750e6, 1750e6, 3750e6, 7750e6, 12750e6, 17750e6, 18e9, 18250e6, 18500e6}
		if !slices.Equal(tries, want) {
			t.Errorf("tries at %v, want %v", tries, want)
		}
	})
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) lines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Split(strings.TrimSpace(l.b.String()), "\n")
}

// breakTables makes every query of the jobs fail, as a lost database would.
func breakTables(t *testing.T, db record.DB) {
	t.Helper()
	statements := []string{"ALTER SCHEMA grail_jobs RENAME TO gone"}
	if isSQLite(db) {
		statements = []string{
			"ALTER TABLE grail_jobs_pending RENAME TO gone_pending",
			"ALTER TABLE grail_jobs_recurring_tasks RENAME TO gone_tasks",
		}
	}
	for _, statement := range statements {
		_, err := db.Exec(t.Context(), statement)
		check(t, err)
	}
}

// With WithLogging, a service that can't reach its tables writes one line for each try and
// tries less and less often. An observer still gets every event.
func TestServicesLogOneLineForEachTry(t *testing.T) {
	t.Parallel()
	for name, operation := range map[string]string{"worker": "poll", "dispatcher": "dispatch", "scheduler": "schedule_"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachEngine(t, func(t *testing.T, _ engine, db record.DB) {
				poll, err := lanes.Handle(func(context.Context, int64, string) error { return nil }).Poll(db)
				check(t, err)
				var logs lockedBuffer
				ctx, stop := context.WithTimeout(WithLogging(t.Context(), slog.New(slog.NewJSONHandler(&logs, nil))), time.Second)
				defer stop()
				breakTables(t, db)
				const interval = 10 * time.Millisecond
				switch name {
				case "worker":
					check(t, Worker{Queues: []Poll{poll}, Concurrency: 3, Interval: interval}.Run(ctx))
				case "dispatcher":
					check(t, Dispatcher{Interval: interval, DisableBatchMaintenance: true, DisableConcurrencyMaintenance: !isSQLite(db)}.Run(ctx, db))
				case "scheduler":
					s := Scheduler{Interval: interval, OnError: errorHandler("scheduler", nil)}
					if isSQLite(db) {
						pool, err := sqlite.UnwrapPool(db)
						check(t, err)
						check(t, s.sqliteLoop(ctx, pool))
					} else {
						check(t, s.runTicks(ctx, db))
					}
				}
				// After 0, 10, 30, 70, 150, 310 and 630 ms. Up to three goroutines start together.
				lines := logs.lines()
				if len(lines) < 4 || len(lines) > 9 {
					t.Errorf("%d lines in a second, want about 7:\n%s", len(lines), strings.Join(lines, "\n"))
				}
				for _, line := range lines {
					var got struct{ Msg, Operation, Queue string }
					check(t, json.Unmarshal([]byte(line), &got))
					if got.Msg != "application error" || !strings.HasPrefix(got.Operation, operation) {
						t.Errorf("unexpected line: %s", line)
					}
					if name == "worker" && got.Queue != string(lanes) {
						t.Errorf("no queue: %s", line)
					}
				}
			})
		})
	}
}

// failsClaim is a Poll that can't reach its queue.
func failsClaim(queue string, err error) Poll {
	return func(ctx context.Context) (bool, error) {
		observer(ctx).emit(ctx, Event{Kind: Claim, Execution: Execution{Queue: queue}, Err: err})
		return false, err
	}
}

// An operation's own line stays when no other line has its error.
func TestHeldLines(t *testing.T) {
	t.Parallel()
	first, second := errors.New("first"), errors.New("second")
	broken := func(ctx context.Context) (int64, bool, error) {
		observer(ctx).emit(ctx, Event{Kind: SweepStalledBatches, Err: first})
		return 0, false, first
	}
	for name, test := range map[string]struct {
		poll Poll
		want []string // Parts of the lines, for LogEvents alone.
	}{
		"returned": {failsClaim("a", first), []string{"event=thread_error operation=poll queue=a"}},
		"wrapped": {func(ctx context.Context) (bool, error) {
			worked, err := failsClaim("a", first)(ctx)
			return worked, fmt.Errorf("poll: %w", err)
		}, []string{"event=thread_error operation=poll queue=a"}},
		"handled": {func(ctx context.Context) (bool, error) {
			_, _ = failsClaim("a", first)(ctx)
			return false, nil
		}, []string{"event=claim queue=a"}},
		"second one returned": {func(ctx context.Context) (bool, error) {
			_, _ = failsClaim("a", first)(ctx)
			return failsClaim("b", second)(ctx)
		}, []string{"event=claim queue=a", "event=thread_error operation=poll queue=b"}},
		"same error twice": {func(ctx context.Context) (bool, error) {
			_, _ = failsClaim("a", first)(ctx)
			return failsClaim("b", first)(ctx)
		}, []string{"event=claim queue=a", "event=thread_error operation=poll queue=b"}},
		"before a job": {func(ctx context.Context) (bool, error) {
			_, _ = failsClaim("a", first)(ctx)
			ctx = claimed(ctx)
			observer(ctx).emit(ctx, Event{Kind: DispatchScheduled, Err: second})
			return true, nil
		}, []string{"event=claim queue=a", "event=dispatch_scheduled"}},
		"sweep": {MaintenancePoll(broken), []string{"event=thread_error operation=poll"}},
		"handled in a sweep": {MaintenancePoll(func(ctx context.Context) (int64, bool, error) {
			_, _, _ = broken(ctx)
			return 0, false, nil
		}), []string{"event=sweep_stalled_batches"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var logs lockedBuffer
			ctx := WithObserver(t.Context(), LogEvents(slog.New(slog.NewTextHandler(&logs, nil))))
			_, _ = runPoll(ctx, test.poll)
			lines := logs.lines()
			if len(lines) != len(test.want) {
				t.Fatalf("got %q, want %q", lines, test.want)
			}
			for i, part := range test.want {
				if !strings.Contains(lines[i], part) {
					t.Errorf("line %q, want %q", lines[i], part)
				}
			}
		})
	}
}

// A Poll that panics doesn't lose the failure before it.
func TestHeldLinesSurvivePanic(t *testing.T) {
	t.Parallel()
	var logs lockedBuffer
	ctx := WithObserver(t.Context(), LogEvents(slog.New(slog.NewTextHandler(&logs, nil))))
	func() {
		defer func() { _ = recover() }()
		_, _ = runPoll(ctx, func(ctx context.Context) (bool, error) {
			_, _ = failsClaim("a", errDown)(ctx)
			panic("broken")
		})
	}()
	if lines := logs.lines(); len(lines) != 2 || !strings.Contains(lines[1], "event=claim queue=a") {
		t.Errorf("got %q", lines)
	}
}

// A panic with the claim's own error is one failure.
func TestPanicWithClaimError(t *testing.T) {
	t.Parallel()
	var logs lockedBuffer
	ctx := WithObserver(t.Context(), LogEvents(slog.New(slog.NewTextHandler(&logs, nil))))
	func() {
		defer func() { _ = recover() }()
		_, _ = runPoll(ctx, func(ctx context.Context) (bool, error) {
			_, err := failsClaim("a", errDown)(ctx)
			panic(err)
		})
	}()
	if lines := logs.lines(); len(lines) != 1 || !strings.Contains(lines[0], "event=thread_error operation=poll queue=a") {
		t.Errorf("got %q", lines)
	}
}

// A failure that was handled shows while the next step still hangs.
func TestHeldLineDoesNotWaitLong(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var logs lockedBuffer
		ctx := WithObserver(t.Context(), LogEvents(slog.New(slog.NewTextHandler(&logs, nil))))
		_, err := runPoll(ctx, func(ctx context.Context) (bool, error) {
			_, _ = failsClaim("a", errDown)(ctx)
			time.Sleep(2 * maxHold)
			if lines := logs.lines(); !strings.Contains(lines[0], "event=claim queue=a") {
				t.Errorf("got %q", lines)
			}
			return false, nil
		})
		check(t, err)
	})
}

// Queues that fail at the same moment each keep their line.
func TestHeldLinesTogether(t *testing.T) {
	t.Parallel()
	var logs lockedBuffer
	ctx := WithObserver(t.Context(), LogEvents(slog.New(slog.NewTextHandler(&logs, nil))))
	const queues = 200
	_, err := runPoll(ctx, func(ctx context.Context) (bool, error) {
		var group sync.WaitGroup
		start := make(chan struct{})
		for i := range queues {
			group.Go(func() {
				<-start
				_, _ = failsClaim(strconv.Itoa(i), errors.New("down"))(ctx)
			})
		}
		close(start)
		group.Wait()
		return false, nil
	})
	check(t, err)
	if lines := logs.lines(); len(lines) != queues {
		t.Errorf("%d lines for %d failures", len(lines), queues)
	}
}

// A line that's being written when its poll ends is there afterwards, and only once.
func TestHeldLineBeingWritten(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	var written int
	l := &line{err: errDown, write: func(bool) {
		close(started)
		time.Sleep(20 * time.Millisecond)
		written++
	}}
	go l.flush(false) // As the timer does.
	<-started
	l.flush(true)
	if written != 1 {
		t.Errorf("written %d times", written)
	}
}

type brokenHandler struct{ slog.Handler }

func (brokenHandler) Enabled(context.Context, slog.Level) bool  { return true }
func (brokenHandler) Handle(context.Context, slog.Record) error { panic("broken logger") }

// A logger that panics doesn't stop a service, even for a held line.
func TestHeldLineSurvivesLogger(t *testing.T) {
	t.Parallel()
	ctx := WithObserver(t.Context(), LogEvents(slog.New(brokenHandler{})))
	if _, err := runPoll(ctx, failsClaim("a", errDown)); !errors.Is(err, errDown) {
		t.Error(err)
	}
}

// The thread_error event is the line if WithLogging's report isn't written.
func TestLoggingWithoutTheReport(t *testing.T) {
	t.Parallel()
	for name, send := range map[string]report.Subscriber{"disabled": nil, "replaced": func(context.Context, report.Event) {}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var logs lockedBuffer
			ctx := WithLogging(t.Context(), slog.New(slog.NewTextHandler(&logs, nil)))
			_, _ = runPoll(report.WithSubscriber(ctx, "log", send), failsClaim("a", errDown))
			if lines := logs.lines(); len(lines) != 1 || !strings.Contains(lines[0], "event=thread_error") {
				t.Errorf("got %q", lines)
			}
		})
	}
}

// Failed maintenance writes one line for each operation.
func TestMaintenanceLogsOneLine(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, _ engine, db record.DB) {
		lite := isSQLite(db)
		statements := []string{"ALTER FUNCTION grail_jobs.try_release RENAME TO a", "ALTER TABLE grail_jobs.batches RENAME TO b", "ALTER TABLE grail_jobs.processes RENAME TO c"}
		want := []string{"prune", "sweep_batches", "sweep_blocked"}
		if lite {
			// Dispatching recovers blocked jobs itself.
			statements = []string{"ALTER TABLE grail_jobs_batches RENAME TO b", "ALTER TABLE grail_jobs_processes RENAME TO c"}
			want = want[:2]
		}
		for _, statement := range statements {
			_, err := db.Exec(t.Context(), statement)
			check(t, err)
		}
		var logs lockedBuffer
		ctx, stop := context.WithTimeout(WithLogging(t.Context(), slog.New(slog.NewJSONHandler(&logs, nil))), 500*time.Millisecond)
		defer stop()
		store, err := processDatabase(db)
		check(t, err)
		var group sync.WaitGroup
		group.Go(func() {
			s := Supervisor{Heartbeat: time.Second, Timeout: time.Minute, OnError: errorHandler("supervisor", nil)}
			s.maintain(ctx, store)
		})
		if lite {
			check(t, Dispatcher{Interval: 10 * time.Millisecond}.Run(ctx, db))
		} else {
			// Dispatching needs what's broken here, and would add its own lines.
			d := Dispatcher{OnError: errorHandler("dispatcher", nil)}
			d.sweep(ctx, db, d.settings())
		}
		group.Wait()
		var got []string
		for _, line := range logs.lines() {
			var fields struct{ Msg, Operation string }
			check(t, json.Unmarshal([]byte(line), &fields))
			if fields.Msg != "application error" {
				t.Errorf("unexpected line: %s", line)
			}
			got = append(got, fields.Operation)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	})
}

// A task that can't be enqueued waits longer after each try, and the others keep their pace.
func TestFailingTaskWaitsAlone(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, e engine, db record.DB) {
		const broken, healthy = Queue[int]("broken"), Queue[int]("healthy")
		ctx, stop := context.WithTimeout(t.Context(), time.Minute)
		defer stop()
		var tasks []Task
		for _, q := range []Queue[int]{broken, healthy} {
			task, err := Recurring(string(q), "@every 1h", q, 1, Options{})
			check(t, err)
			tasks = append(tasks, task)
		}
		refuse := []string{"ALTER TABLE grail_jobs.pending ADD CONSTRAINT refused CHECK (queue<>'broken')"}
		if isSQLite(db) {
			refuse = []string{"CREATE TRIGGER refused BEFORE INSERT ON grail_jobs_pending WHEN NEW.queue='broken' BEGIN SELECT RAISE(ABORT,'refused'); END"}
		}
		s := Scheduler{Interval: 10 * time.Millisecond, Static: tasks, OnError: func(error) {}}
		check(t, s.Sync(ctx, db))
		for _, statement := range append(refuse, e.overdue) {
			_, err := db.Exec(ctx, statement)
			check(t, err)
		}
		var mu sync.Mutex
		tries := map[string]int{}
		s.Static = nil
		check(t, s.Run(WithObserver(ctx, func(_ context.Context, event Event) {
			if event.Kind != EnqueueRecurring {
				return
			}
			mu.Lock()
			tries[event.TaskKey]++
			ran := event.TaskKey == string(healthy)
			if tries[string(healthy)] == 30 {
				stop()
			}
			mu.Unlock()
			if ran {
				_, err := db.Exec(context.WithoutCancel(ctx), e.overdue+" WHERE task_key='healthy'")
				check(t, err)
			}
		}), db))
		// Without its own wait, the broken task would be tried on all 30 ticks.
		if tries["broken"] < 2 || tries["broken"] > 15 || tries["healthy"] < 30 {
			t.Error(tries)
		}
	})
}

func TestTaskWaits(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		waits, run := new(taskWaits), taskRun{1, 100}
		start := time.Now()
		var tries []time.Duration
		for time.Since(start) < 15*time.Second {
			if !waits.waiting(run) {
				tries = append(tries, time.Since(start))
				waits.tried(run, true, 250*time.Millisecond)
			}
			if waits.waiting(taskRun{1, 101}) || waits.waiting(taskRun{2, 100}) {
				t.Fatal("held up another run")
			}
			time.Sleep(250 * time.Millisecond)
		}
		if want := []time.Duration{0, 250e6, 750e6, 1750e6, 3750e6, 7750e6, 12750e6}; !slices.Equal(tries, want) {
			t.Errorf("tries at %v, want %v", tries, want)
		}
		// A try can take longer than anything is kept.
		time.Sleep(2 * forgetTaskWait)
		waits.tried(run, true, 250*time.Millisecond)
		if waits.runs[run].failures != 8 {
			t.Errorf("started over after %d failures", waits.runs[run].failures)
		}
		waits.tried(run, false, time.Second)
		if len(waits.runs) != 0 {
			t.Error("kept a run that was enqueued")
		}
		waits.tried(run, true, time.Second)
		time.Sleep(2 * forgetTaskWait)
		waits.tried(taskRun{2, 200}, true, time.Second)
		if len(waits.runs) != 1 {
			t.Error("kept a run that is gone")
		}
	})
}
