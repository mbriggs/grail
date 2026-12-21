//go:build !grail_sqlite

package job

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record/pg"
)

type renewFunc func(context.Context) (pgconn.CommandTag, error)

func (f renewFunc) Exec(ctx context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	return f(ctx)
}

var errOutage = errors.New("connection unavailable")

func TestHeartbeatHistories(t *testing.T) {
	t.Parallel()
	runCase := testcases.Expect(t, 1<<4)
	// All success/transient-failure prefixes of length four end in
	// definitive ownership loss. Only confirmed writes extend the lease.
	for mask := 0; mask < 16; mask++ {
		runCase(fmt.Sprintf("%04b", mask), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				deadline := time.Now().Add(lease)
				n := 0
				db := renewFunc(func(ctx context.Context) (pgconn.CommandTag, error) {
					if d, ok := ctx.Deadline(); !ok || d.After(deadline) || !time.Now().Before(deadline) {
						t.Fatal("attempt outside lease", d, deadline)
					}
					n++
					if n == 5 {
						return pgconn.NewCommandTag("UPDATE 0"), nil
					}
					if mask&(1<<(n-1)) != 0 {
						return pgconn.CommandTag{}, errOutage
					}
					deadline = time.Now().Add(lease)
					return pgconn.NewCommandTag("UPDATE 1"), nil
				})
				err := jobrun.Heartbeat(t.Context(), time.Now(), func() {}, func(ctx context.Context) error { return (claim{}).renew(ctx, db) })
				if n != 5 || !errors.Is(err, ErrClaimLost) {
					t.Fatalf("calls=%d err=%v", n, err)
				}
			})
		})
	}
}

func TestHeartbeatOutage(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		calls := 0
		db := renewFunc(func(ctx context.Context) (pgconn.CommandTag, error) {
			calls++
			if calls > 60 {
				t.Fatal("unbounded retries")
			}
			if calls > 1 {
				<-ctx.Done()
			}
			return pgconn.CommandTag{}, errOutage
		})
		err := jobrun.Heartbeat(t.Context(), time.Now(), func() {}, func(ctx context.Context) error { return (claim{}).renew(ctx, db) })
		if time.Since(start) != lease || !errors.Is(err, ErrClaimLost) || !errors.Is(err, errOutage) {
			t.Fatal(time.Since(start), err)
		}
	})
}

func TestGraceReleasesClaim(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	const q Queue[int] = "cleanup"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), 1) }))
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	w := Worker{Grace: time.Millisecond, OnError: func(err error) { t.Error(err) }, Queues: []Poll{func(work context.Context) (bool, error) {
		return pollOne(work, db, q.Handle(func(handler context.Context, _ int64, _ int) error {
			cancel()
			<-handler.Done()
			return fmt.Errorf("stopping: %w", handler.Err())
		}))
	}}}
	check(t, w.Run(run))
	next, err := take(ctx, db, string(q), 0)
	check(t, err)
	if next.attempt != 1 {
		t.Fatalf("interruption cost an attempt: %d", next.attempt)
	}
}

func TestHeartbeatDuringUnwind(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		beats := 0
		db := renewFunc(func(ctx context.Context) (pgconn.CommandTag, error) {
			if ctx.Err() != nil {
				t.Error("renewal inherited cancellation")
			}
			beats++
			return pgconn.NewCommandTag("UPDATE 1"), nil
		})
		err := (claim{polled: time.Now()}).guard(ctx, db, func(work context.Context) {
			cancel()
			<-work.Done()
			time.Sleep(lease + time.Second)
		})
		check(t, err)
		if beats != 3 {
			t.Fatalf("renewed %d times during unwind", beats)
		}
	})
}

func TestHeartbeatDelayedStart(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := claim{polled: time.Now()}
		time.Sleep(lease)
		db := renewFunc(func(ctx context.Context) (pgconn.CommandTag, error) { return pgconn.NewCommandTag("UPDATE 0"), nil })
		err := c.guard(t.Context(), db, func(context.Context) { t.Error("started after lease expiry") })
		if !errors.Is(err, ErrClaimLost) {
			t.Fatal(err)
		}
	})
}

func TestGraceClassification(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(errGraceExpired)
	for _, err := range []error{nil, errors.New("write failed"), errors.Join(context.Canceled, errOutage), context.DeadlineExceeded} {
		if graceInterrupted(ctx, err) {
			t.Fatal("lost application outcome", err)
		}
	}
	if graceInterrupted(t.Context(), context.Canceled) {
		t.Fatal("application cancellation classified as shutdown")
	}
}

// The database clock, rather than a worker's local timer, decides whether
// a delayed heartbeat may extend a lease. Exercise both sides of takeover.
func TestLeaseHandoff(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const q Queue[int] = "handoff"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), 7) }))
	started := make(chan int64, 1)
	done := make(chan error, 1)
	finish := make(chan struct{})
	go func() {
		_, err := pollOne(ctx, db, q.Handle(func(ctx context.Context, id int64, _ int) error {
			started <- id
			select {
			case <-finish:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}))
		done <- err
	}()
	var old claim
	select {
	case old.id = <-started:
	case err := <-done:
		t.Fatal("first worker", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	check(t, db.QueryRow(ctx, "UPDATE grail_jobs.pending SET available_at=clock_timestamp() WHERE id=$1 RETURNING claim_token", old.id).Scan(&old.token))
	if err := old.renew(ctx, db); !errors.Is(err, ErrClaimLost) {
		t.Errorf("expired grant renewed: %v", err)
		_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
		check(t, err)
	}
	worked, err := pollOne(ctx, db, q.Handle(func(ctx context.Context, id int64, _ int) error {
		close(finish)
		if id != old.id {
			return errors.New("wrong job")
		}
		if err := <-done; !errors.Is(err, ErrClaimLost) {
			return errors.Join(errors.New("stale completion did not report a lost claim"), err)
		}
		if err := old.renew(ctx, db); !errors.Is(err, ErrClaimLost) {
			return errors.Join(errors.New("stale renewal did not report a lost claim"), err)
		}
		return nil
	}))
	if !worked || err != nil {
		t.Fatal(worked, err)
	}
}

func TestHeartbeatLossDuringStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		started := make(chan struct{})
		db := renewFunc(func(ctx context.Context) (pgconn.CommandTag, error) {
			close(started)
			<-ctx.Done()
			return pgconn.NewCommandTag("UPDATE 0"), nil
		})
		err := (claim{polled: time.Now()}).guard(t.Context(), db, func(context.Context) { <-started })
		if !errors.Is(err, ErrClaimLost) {
			t.Fatalf("stop hid ownership loss: %v", err)
		}
	})
}

func TestGraceTransactionalRollback(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "grace"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), 1) }))
	run, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	w := Worker{Grace: time.Millisecond, OnError: func(err error) { t.Error(err) }, Queues: []Poll{func(work context.Context) (bool, error) {
		return pollOne(work, db, q.HandleTx(func(inner context.Context, tx pgx.Tx, _ int64, _ int) error {
			if err := q.Enqueue(inner, pg.WrapTx(tx), 2); err != nil {
				return err
			}
			cancel()
			<-inner.Done()
			return inner.Err()
		}))
	}}}
	check(t, w.Run(run))
	var total, ready int
	check(t, db.QueryRow(ctx, "SELECT count(*),count(*) FILTER (WHERE claim_token IS NULL AND attempts=0) FROM grail_jobs.pending").Scan(&total, &ready))
	if total != 1 || ready != 1 {
		t.Fatal(total, ready)
	}
	for _, e := range *events {
		if e.Kind == Interrupted && e.Err == nil {
			return
		}
	}
	t.Fatal("missing clean interruption", *events)
}

func TestGracePreservesProgressAndReservation(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "grace"
	opts := Options{Concurrency: Concurrency{Key: "same", Duration: time.Minute}}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2}, opts) }))
	runner := Runner[int]{Queue: q, Resume: &ResumePolicy[int]{}}
	run, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	completed := 0
	step := func(ctx context.Context) error {
		return (Step{Name: "once"}).Run(ctx, func() error { completed++; return nil })
	}
	w := Worker{Grace: time.Millisecond, OnError: func(err error) { t.Error(err) }, Queues: []Poll{func(work context.Context) (bool, error) {
		return pollOne(work, db, runner.Handle(func(inner context.Context, id int64, _ int) error {
			if err := step(inner); err != nil {
				return err
			}
			if _, err := db.Exec(inner, "UPDATE grail_jobs.pending SET reserved_until=clock_timestamp()-interval '1 minute' WHERE id=$1", id); err != nil {
				return err
			}
			cancel()
			<-inner.Done()
			return inner.Err()
		}))
	}}}
	check(t, w.Run(run))
	worked, err := pollOne(ctx, db, runner.Handle(func(ctx context.Context, _ int64, value int) error {
		if value != 1 {
			t.Errorf("lost reservation to %d", value)
		}
		return step(ctx)
	}))
	if err != nil || !worked || completed != 1 {
		t.Fatal(err, worked, completed)
	}
}

func TestWorkerIdleAfterPollErrors(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		failure := errors.New("handler")
		finish := func(storage error) error {
			work, a := beginAttempt(t.Context(), "test", claim{})
			a.result = resolution{action: park, cause: failure}
			return a.finish(work, storage)
		}
		recorded := finish(nil)
		for _, tc := range []struct {
			err   error
			delay time.Duration
		}{
			{fmt.Errorf("poll: %w", errors.Join(recorded, nil)), 0},
			{errors.Join(recorded, errOutage), time.Minute},
			{finish(errOutage), time.Minute},
			{finish(recorded), time.Minute},
			{errOutage, time.Minute},
			{new(cyclicJobError), time.Minute},
		} {
			ctx, cancel := context.WithCancel(t.Context())
			start := time.Now()
			calls := 0
			poll := func(context.Context) (bool, error) {
				calls++
				if calls == 1 {
					return true, tc.err
				}
				cancel()
				return false, nil
			}
			w := Worker{Queues: []Poll{poll}, Interval: time.Minute, OnError: func(error) {}}
			check(t, w.Run(ctx))
			cancel()
			if elapsed := time.Since(start); elapsed != tc.delay || calls != 2 {
				t.Fatalf("%T: %d polls in %v, want %v", tc.err, calls, elapsed, tc.delay)
			}
		}
	})
}

// A row lock alone doesn't create a new tuple version. A waiting UPDATE
// can reuse its pre-lock predicate even when the database clock has advanced.
func TestHeartbeatLockExpiry(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const q Queue[int] = "locked"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), 1) }))
	job, err := take(ctx, db, string(q), 1)
	check(t, err)
	s := Supervisor{Timeout: time.Minute}
	r, err := s.register(ctx, db, Scheduler{}.Process("scheduler"), "test", "local")
	check(t, err)
	worker, err := db.Acquire(ctx)
	check(t, err)
	defer worker.Release()
	process, err := db.Acquire(ctx)
	check(t, err)
	defer process.Release()
	lock, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, lock)

	// Set one deadline on committed rows, then hold both without changing
	// them. Establish actual lock waits before letting either grant expire.
	var deadline time.Time
	check(t, db.QueryRow(ctx, `WITH deadline AS (SELECT clock_timestamp()+interval '750 ms' AS at),
 pending AS (UPDATE grail_jobs.pending SET available_at=deadline.at FROM deadline WHERE id=$1)
 UPDATE grail_jobs.processes SET expires_at=deadline.at FROM deadline WHERE id=$2 RETURNING expires_at`, job.id, r.id).Scan(&deadline))
	_, err = lock.Exec(ctx, "SELECT FROM grail_jobs.pending, grail_jobs.processes FOR UPDATE")
	check(t, err)
	workerPID, processPID := worker.Conn().PgConn().PID(), process.Conn().PgConn().PID()
	var claimed, registered error
	var wg sync.WaitGroup
	wg.Go(func() { claimed = job.renew(ctx, worker) })
	wg.Go(func() { registered = r.renew(ctx, process, s.Timeout) })
	defer func() { cancel(); wg.Wait() }()
	for {
		var waiting, live bool
		check(t, lock.QueryRow(ctx, `SELECT pg_backend_pid()=ANY(pg_blocking_pids($1))
 AND pg_backend_pid()=ANY(pg_blocking_pids($2)), clock_timestamp()<$3`,
			workerPID, processPID, deadline).Scan(&waiting, &live))
		if !live {
			t.Fatal("did not establish both lock waits before expiry")
		}
		if waiting {
			break
		}
	}
	_, err = lock.Exec(ctx, "SELECT pg_sleep_until($1)", deadline)
	check(t, err)
	// During the wait neither recovery path should block or take the row.
	if n, pruneProcessesErr := jobadmin.PruneProcesses(ctx, db, 1); pruneProcessesErr != nil || n != 0 {
		t.Fatalf("pruned a locked process: %d, %v", n, pruneProcessesErr)
	}
	if _, takeErr := take(ctx, db, string(q), 1); !errors.Is(takeErr, pgx.ErrNoRows) {
		t.Fatalf("locked job poll returned %v", takeErr)
	}
	check(t, lock.Commit(ctx))
	wg.Wait()
	if !errors.Is(claimed, ErrClaimLost) {
		t.Errorf("late claim renewal returned %v", claimed)
	}
	if !errors.Is(registered, ErrRegistrationLost) {
		t.Errorf("late registration renewal returned %v", registered)
	}
	n, err := jobadmin.PruneProcesses(ctx, db, 1)
	check(t, err)
	if n != 1 {
		t.Errorf("expired registration not pruned")
	}
	next, err := take(ctx, db, string(q), 1)
	check(t, err)
	if next.id != job.id || next.token == job.token {
		t.Fatal("expected a fresh token on the expired job")
	}
}

// Worker goroutines share the same maintenance poller. A slow sweep must
// leave the other workers free to rotate, even after the interval expires.
func TestSharedMaintenancePoll(t *testing.T) {
	t.Parallel()
	if (Worker{Queues: []Poll{MaintenancePoll(nil)}}).Check() == nil {
		t.Fatal("accepted a nil sweep")
	}
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		release := make(chan struct{})
		done := make(chan struct{})
		calls := 0
		poll := MaintenancePoll(func(context.Context) (int64, bool, error) {
			calls++
			if calls == 1 {
				<-release
				return 0, false, errOutage
			}
			return 1, false, nil
		})
		go func() {
			defer close(done)
			if worked, err := poll(ctx); worked || !errors.Is(err, errOutage) {
				t.Errorf("first sweep: %v %v", worked, err)
			}
		}()
		synctest.Wait()
		time.Sleep(time.Minute)
		if worked, err := poll(ctx); worked || err != nil || calls != 1 {
			t.Errorf("overlapping sweep: %v %v calls=%d", worked, err, calls)
		}
		close(release)
		<-done
		for _, want := range []bool{true, false} {
			if worked, err := poll(ctx); worked != want || err != nil || calls != 2 {
				t.Errorf("after release: %v %v calls=%d", worked, err, calls)
			}
		}
	})
}

func TestMaintenancePageFailure(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		calls := 0
		poll := MaintenancePoll(func(context.Context) (int64, bool, error) {
			calls++
			if calls == 2 {
				return 0, true, errOutage
			}
			return 0, true, nil
		})
		if worked, err := poll(ctx); !worked || err != nil {
			t.Fatal(worked, err)
		}
		time.Sleep(30 * time.Second)
		if worked, err := poll(ctx); worked || !errors.Is(err, errOutage) {
			t.Fatal(worked, err)
		}
		if worked, err := poll(ctx); worked || err != nil || calls != 2 {
			t.Fatal("retried immediately", worked, err, calls)
		}
		time.Sleep(30 * time.Second)
		if worked, err := poll(ctx); !worked || err != nil || calls != 3 {
			t.Fatal("lost original deadline", worked, err, calls)
		}
	})
}
