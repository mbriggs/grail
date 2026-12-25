package job

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testdb"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/report"
)

func waitProcesses(t *testing.T, db *pgxpool.Pool, match func([]jobadmin.ProcessStatus) bool) []jobadmin.ProcessStatus {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		rows, err := jobadmin.Processes(ctx, pg.Wrap(db))
		check(t, err)
		if match(rows) {
			return rows
		}
		select {
		case <-ctx.Done():
			t.Fatalf("processes: %+v", rows)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func TestSupervisorGroup(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	const q Queue[int] = "supervised"
	check(t, pgx.BeginFunc(t.Context(), db, func(tx pgx.Tx) error { return q.Enqueue(t.Context(), pg.WrapTx(tx), 7) }))
	release := make(chan struct{})
	var jobID, claimProcess atomic.Int64
	parent, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	ctx, cancel := context.WithCancel(WithObserver(parent, func(_ context.Context, e Event) {
		if e.Kind == Claim {
			claimProcess.Store(e.ProcessID)
		}
		if e.Kind == Started {
			jobID.Store(e.ProcessID)
		}
	}))
	defer cancel()
	poll := func(ctx context.Context) (bool, error) {
		return pollOne(ctx, db, q.Handle(func(ctx context.Context, id int64, v int) error {
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}))
	}
	s := Supervisor{Heartbeat: 30 * time.Millisecond, Timeout: 2 * time.Second}
	done := make(chan error, 1)
	go func() {
		done <- s.Run(ctx, pg.Wrap(db), Worker{Queues: []Poll{poll}, Concurrency: 2, Grace: 3 * time.Second}.Process("reports"), Scheduler{Concurrency: 3}.Process("calendar"))
	}()
	rows := waitProcesses(t, db, func(rows []jobadmin.ProcessStatus) bool { return len(rows) == 2 && rows[0].Active == 1 })
	first, second := rows[0], rows[1]
	if first.ID != claimProcess.Load() || first.ID != jobID.Load() || first.Name != "reports" || first.Kind != "worker" || first.PID != os.Getpid() || first.Concurrency != 2 || first.Expired || first.Hostname == "" || first.Supervisor == "" || first.Supervisor != second.Supervisor || second.Kind != "scheduler" || second.Concurrency != 3 {
		t.Fatal(rows)
	}
	cancel()
	// Graceful shutdown keeps a draining worker registered and heartbeating.
	waitProcesses(t, db, func(rows []jobadmin.ProcessStatus) bool {
		return len(rows) == 1 && rows[0].ID == first.ID && rows[0].HeartbeatAt.After(first.HeartbeatAt)
	})
	close(release)
	select {
	case err := <-done:
		check(t, err)
	case <-parent.Done():
		t.Fatal("drain stalled")
	}
	rows, err := jobadmin.Processes(t.Context(), pg.Wrap(db))
	check(t, err)
	if len(rows) != 0 {
		t.Fatal(rows)
	}
	stats, err := q.Stats(t.Context(), pg.Wrap(db))
	check(t, err)
	if stats != (Stats{}) {
		t.Fatal(stats)
	}
}

func TestSupervisorReplacesOnlyLostProcess(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	reports := make(chan report.Event, 8)
	ctx = report.WithSubscriber(ctx, "capture", func(_ context.Context, e report.Event) {
		select {
		case reports <- e:
		default:
		}
	})
	failed := make(chan error, 8)
	// Heartbeat also sets the SQL timeout for pruning and renewal. Leave
	// room for both on a busy disk, where half a second is not enough and the
	// scheduler reports a timeout of its own. Removing the
	// registration below drives replacement independently of lease expiry.
	s := Supervisor{Heartbeat: 3 * time.Second, Timeout: 12 * time.Second, RestartDelay: time.Millisecond, OnError: func(err error) {
		select {
		case failed <- err:
		default:
		}
	}}
	var calls atomic.Int32
	worker := Worker{Queues: []Poll{func(context.Context) (bool, error) {
		if calls.Add(1) == 1 {
			panic("poll failed")
		}
		return false, nil
	}}}
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx, pg.Wrap(db), worker.Process("worker"), Scheduler{}.Process("scheduler")) }()
	waitError := func(match func(error) bool) {
		t.Helper()
		for {
			select {
			case err := <-failed:
				if match(err) {
					return
				}
			case <-ctx.Done():
				t.Fatal("no failure reported")
			}
		}
	}
	waitError(func(err error) bool { return strings.Contains(err.Error(), "poll failed") })
	rows := waitProcesses(t, db, func(p []jobadmin.ProcessStatus) bool {
		return len(p) == 2 && p[0].Kind == "scheduler" && p[1].Kind == "worker"
	})
	_, err := db.Exec(ctx, "DELETE FROM grail_jobs.processes WHERE id=$1", rows[1].ID)
	check(t, err)
	waitError(func(err error) bool { return errors.Is(err, ErrRegistrationLost) })
	waitProcesses(t, db, func(p []jobadmin.ProcessStatus) bool {
		return len(p) == 2 && p[0].ID == rows[0].ID && p[1].ID > rows[1].ID && p[1].Supervisor == rows[1].Supervisor
	})
	cancel()
	check(t, <-done)
	if len(reports) != 2 {
		close(reports)
		for e := range reports {
			t.Logf("report %v: %v", e.Fields, e.Err)
		}
		t.Fatal("expected exactly two reports after two restarts")
	}
	poll, beat := <-reports, <-reports
	if poll.Fields["operation"] != "poll" || poll.Fields["process"] != "worker" || poll.Fields["process_id"] == "" || poll.Handled || poll.Source != "application.solid_queue" {
		t.Fatal(poll.Fields)
	}
	if beat.Fields["operation"] != "heartbeat" || beat.Fields["process"] != "worker" || beat.Fields["process_id"] != strconv.FormatInt(rows[1].ID, 10) || !errors.Is(beat.Err, ErrRegistrationLost) || beat.Handled {
		t.Fatal(beat.Fields, beat.Err)
	}
}

type rejectedHeartbeat struct {
	processStore
	failure error
}

func (db rejectedHeartbeat) renew(context.Context, *registration, time.Duration) error {
	return db.failure
}

func TestSupervisorExpiredRegistration(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s := Supervisor{Heartbeat: 500 * time.Millisecond, Timeout: time.Minute}
	p := Scheduler{}.Process("scheduler")
	r, err := s.register(ctx, pg.Wrap(db), p, "test", "local")
	check(t, err)
	_, err = db.Exec(ctx, `CREATE FUNCTION reject_heartbeat() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'unavailable'; END $$;
 CREATE TRIGGER reject BEFORE UPDATE ON grail_jobs.processes FOR EACH ROW EXECUTE FUNCTION reject_heartbeat()`)
	check(t, err)
	// Capture the database failure outside the virtual clock. DDL and
	// connection setup must not consume the monitor's short retry window.
	failure := r.renew(ctx, pg.Wrap(db), s.Timeout)
	if failure == nil || !strings.Contains(failure.Error(), "unavailable") {
		t.Fatalf("expected trigger rejection, got %v", failure)
	}
	synctest.Test(t, func(t *testing.T) {
		last := time.Now()
		reg := &registration{last: last}
		seen := 0
		monitor := Supervisor{Heartbeat: 20 * time.Millisecond, Timeout: 250 * time.Millisecond, OnError: func(err error) {
			if !errors.Is(err, failure) {
				t.Fatal(err)
			}
			seen++
		}}
		monitorErr := monitor.monitor(t.Context(), rejectedHeartbeat{failure: failure}, reg)
		if !errors.Is(monitorErr, ErrRegistrationLost) || seen != 12 || reg.last != last || time.Since(last) != monitor.Timeout {
			t.Fatal(monitorErr, seen, reg.last, time.Since(last))
		}
	})
	_, err = db.Exec(ctx, "DROP TRIGGER reject ON grail_jobs.processes; UPDATE grail_jobs.processes SET expires_at=now()-interval '1 second'")
	check(t, err)
	// Hold up the first heartbeat past its deadline. The supervisor retries, and
	// the retry must still find the registration expired.
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	_, err = tx.Exec(ctx, "LOCK TABLE grail_jobs.processes IN EXCLUSIVE MODE")
	check(t, err)
	late := 0
	s.OnError = func(err error) {
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		if late++; late == 1 {
			check(t, tx.Rollback(ctx))
		}
	}
	r.last = time.Now()
	if err := s.monitor(ctx, postgresProcesses{pg.Wrap(db)}, r); !errors.Is(err, ErrRegistrationLost) {
		t.Fatal("revived expired process", err)
	}
	if late == 0 {
		t.Fatal("the locked heartbeat never timed out")
	}
}

func TestProcessPruningPreservesLeases(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const q Queue[int] = "leased"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), 1) }))
	leased, err := take(ctx, pg.Wrap(db), string(q), 1)
	check(t, err)
	_, err = db.Exec(ctx, `INSERT INTO grail_jobs.processes(supervisor,name,kind,hostname,pid,concurrency,expires_at)
 SELECT 'group','worker','worker','host',n,1,now()+n*interval '1 hour' FROM generate_series(-3,1) n`)
	check(t, err)
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	_, err = tx.Exec(ctx, "SELECT FROM grail_jobs.processes WHERE pid=-3 FOR UPDATE")
	check(t, err)
	for _, want := range []int64{2, 1, 0} {
		n, pruneProcessesErr := jobadmin.PruneProcesses(ctx, pg.Wrap(db), 2)
		check(t, pruneProcessesErr)
		if n != want {
			t.Fatal(n, want)
		}
	}
	check(t, tx.Rollback(ctx))
	n, err := jobadmin.PruneProcesses(ctx, pg.Wrap(db), 2)
	check(t, err)
	rows, err := jobadmin.Processes(ctx, pg.Wrap(db))
	check(t, err)
	if n != 1 || len(rows) != 1 || rows[0].Expired {
		t.Fatal(n, rows)
	}
	check(t, leased.renew(ctx, pg.Wrap(db)))
}

func TestSupervisorValidatesBeforeLaunch(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	s := Supervisor{}
	p := Scheduler{}.Process("one")
	for _, processes := range [][]Process{nil, {p, p}, {p, Scheduler{}.Process("two")}, {p, Worker{}.Process("invalid")}, {Scheduler{Concurrency: -1}.Process("invalid")}, {Scheduler{BatchSize: -1}.Process("invalid")}, {p, {}}} {
		if err := s.Run(ctx, pg.Wrap(db), processes...); err == nil {
			t.Fatal(processes)
		}
	}
	rows, err := jobadmin.Processes(ctx, pg.Wrap(db))
	check(t, err)
	if len(rows) != 0 {
		t.Fatal(rows)
	}
}

func TestRegistrationLossDuringExternalWork(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	const q Queue[int] = "external"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), 1) }))
	started := make(chan struct{})
	canceled := make(chan struct{})
	release := make(chan struct{})
	parent := ctx
	var executions atomic.Int32
	worker := Worker{Grace: 30 * time.Millisecond, Queues: []Poll{func(ctx context.Context) (bool, error) {
		return pollOne(ctx, db, q.Handle(func(work context.Context, id int64, v int) error {
			if executions.Add(1) != 1 {
				return errors.New("duplicate execution")
			}
			close(started)
			<-work.Done()
			close(canceled)
			select {
			case <-release:
				return nil
			case <-parent.Done():
				return work.Err()
			}
		}))
	}}}
	s := Supervisor{Heartbeat: 20 * time.Millisecond, Timeout: 2 * time.Second, RestartDelay: time.Millisecond}
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx, pg.Wrap(db), worker.Process("running")) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			check(t, err)
		case <-time.After(2 * time.Second):
			t.Error("failed to stop supervisor")
		}
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var old int64
	check(t, db.QueryRow(ctx, "DELETE FROM grail_jobs.processes RETURNING id").Scan(&old))
	select {
	case <-canceled:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	rows, err := jobadmin.Processes(ctx, pg.Wrap(db))
	check(t, err)
	if len(rows) > 0 {
		t.Fatal("replacement started before drain", rows)
	}
	stats, err := q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Claimed != 1 {
		t.Fatal("process loss revoked job lease", stats)
	}
	close(release)
	waitProcesses(t, db, func(rows []jobadmin.ProcessStatus) bool { return len(rows) == 1 && rows[0].ID > old })
	stats, err = q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats != (Stats{}) || executions.Load() != 1 {
		t.Fatal(stats, executions.Load())
	}
}

// Remove the live worker's registration while its poll is in progress.
// The poll fails only once loss has initiated the graceful drain.
func TestSupervisorLossDuringPoll(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var mu sync.Mutex
	var stopped, restart error
	var failures []string
	ctx = WithObserver(ctx, func(_ context.Context, e Event) {
		mu.Lock()
		defer mu.Unlock()
		if e.Kind == ThreadError {
			if e.Operation == "heartbeat" && !errors.Is(e.Err, ErrRegistrationLost) {
				t.Errorf("heartbeat failure: %v", e.Err)
			}
			failures = append(failures, e.Operation)
		} else if e.Kind == ProcessStopped {
			stopped = e.Err
		}
	})
	s := Supervisor{Heartbeat: 100 * time.Millisecond, Timeout: 2 * time.Second, OnError: func(err error) {
		mu.Lock()
		restart = err
		mu.Unlock()
		cancel()
	}}
	w := Worker{Grace: time.Millisecond, Queues: []Poll{func(work context.Context) (bool, error) {
		if _, err := db.Exec(work, "DELETE FROM grail_jobs.processes"); err != nil {
			panic(err)
		}
		<-work.Done()
		panic("poll cleanup failed")
	}}}
	check(t, s.Run(ctx, pg.Wrap(db), w.Process("polling")))
	for _, err := range []error{stopped, restart} {
		if !errors.Is(err, ErrRegistrationLost) || !strings.Contains(err.Error(), "poll cleanup failed") {
			t.Fatalf("missing concurrent failure: %v", err)
		}
	}
	if strings.Join(failures, ",") != "poll,heartbeat" {
		t.Fatal(failures)
	}
}

func TestSupervisorParentCancellation(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	cleanup := errors.New("cleanup failed")
	for _, failure := range []error{nil, cleanup} {
		ctx, cancel := context.WithCancelCause(t.Context())
		s := Supervisor{Heartbeat: time.Second, Timeout: time.Minute}
		p := Scheduler{}.Process("scheduler")
		p.serve = func(ctx context.Context, _ processStore) error {
			// The caller's cause belongs to the parent registration.
			cancel(ErrRegistrationLost)
			return errors.Join(ctx.Err(), failure)
		}
		r, err := s.register(ctx, pg.Wrap(db), p, "test", "local")
		check(t, err)
		got := s.runOnce(ctx, postgresProcesses{pg.Wrap(db)}, p, r)
		cancel(nil)
		if !errors.Is(got, failure) || errors.Is(got, ErrRegistrationLost) {
			t.Errorf("parent cancellation with %v returned %v", failure, got)
		}
	}
}

func TestSupervisorCheck(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	task, err := Recurring("daily", "@daily", Queue[int]("labels"), 7, Options{})
	check(t, err)
	w := Worker{Queues: []Poll{func(context.Context) (bool, error) { panic("checked poll") }}}
	s := Supervisor{}
	worker := w.Process("labels")
	clock := Scheduler{Static: []Task{task}, TimeZone: "America/Toronto"}.Process("clock")
	check(t, w.Check())
	check(t, s.Check(worker, clock, Dispatcher{}.Process("dispatch")))
	if s.Timeout != 0 || s.Heartbeat != 0 || s.RestartDelay != 0 || s.OnError != nil {
		t.Fatal("check changed caller defaults")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	before := db.Stat().AcquireCount()
	for _, group := range [][]Process{
		nil, {worker, worker}, {worker, {}}, {w.Process("bad\x00")}, {w.Process("\xff")},
		{worker, Worker{Queues: []Poll{nil}}.Process("broken")},
		{worker, clock, Scheduler{}.Process("other")},
		{worker, Scheduler{Static: []Task{task, task}}.Process("clock")},
		{worker, Scheduler{Static: []Task{{}}}.Process("clock")},
		{worker, Scheduler{TimeZone: "Bad/Zone"}.Process("clock")},
		{worker, Dispatcher{BatchSize: -1}.Process("dispatch")},
	} {
		problem := s.Check(group...)
		if problem == nil {
			t.Fatal("check accepted invalid group", group)
		}
		err := s.Run(ctx, pg.Wrap(db), group...)
		if err == nil || err.Error() != problem.Error() {
			t.Fatalf("check %v, startup %v", problem, err)
		}
	}
	if db.Stat().AcquireCount() != before {
		t.Fatal("invalid group borrowed a database connection")
	}

	for _, invalid := range []string{"x\x00", "\xff"} {
		if _, err := Recurring(invalid, "@daily", Queue[int]("labels"), 1, Options{}); err == nil {
			t.Fatal(invalid)
		}
		if _, err := Recurring("daily", "@daily", Queue[int](invalid), 1, Options{}); err == nil {
			t.Fatal(invalid)
		}
	}
}
