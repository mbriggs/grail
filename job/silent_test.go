package job

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testcases/pgproxy"
	pgtest "github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/report"
)

func shortLimits(t *testing.T, call, app time.Duration) context.Context {
	t.Helper()
	return context.WithValue(t.Context(), limitsKey{}, limits{call: call, app: app})
}

// silentQueue returns the database and a second pool that a test can freeze.
func silentQueue(t *testing.T, conns int32) (db, pool record.DB, raw *pgxpool.Pool, proxy *testcases.Proxy) {
	t.Helper()
	return silentQueueWithin(t, conns, 300*time.Millisecond)
}

func silentQueueWithin(t *testing.T, conns int32, connect time.Duration) (db, pool record.DB, raw *pgxpool.Pool, proxy *testcases.Proxy) {
	t.Helper()
	direct := pgtest.Postgres(t, Migrations())
	raw, proxy = pgproxy.Open(t, direct, func(cfg *pgxpool.Config) {
		cfg.MaxConns = conns
		cfg.ConnConfig.ConnectTimeout = connect
		cfg.PingTimeout = connect
	})
	t.Cleanup(func() {
		proxy.Heal()
		raw.Close()
	})
	return pg.Wrap(direct), pg.Wrap(raw), raw, proxy
}

func enqueueOne(t *testing.T, db record.DB, q Queue[int], n int) {
	t.Helper()
	check(t, db.Transaction(t.Context(), func(tx record.Tx) error { return q.Enqueue(t.Context(), tx, n) }))
}

func waitUntilSaved(t *testing.T, db record.DB, q Queue[int]) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		stats, err := q.Stats(t.Context(), db)
		check(t, err)
		if stats == (Stats{}) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: %+v", q, stats)
		}
	}
}

func within(t *testing.T, limit time.Duration, what string, run func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		run()
	}()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("%s took more than %v", what, limit)
	}
}

// A paused server keeps every connection open and answers nothing. All services give up
// their calls, resume by themselves, and stop on request while it's silent.
func TestRuntimeAndSilentDatabase(t *testing.T) {
	t.Parallel()
	const mails, imports Queue[int] = "mails", "imports"
	db, frozen, raw, proxy := silentQueue(t, 10)
	done := make(chan int, 10)
	runtime := Runtime{
		Handlers: []Handler{
			mails.HandleTx(func(_ context.Context, _ record.Tx, _ int64, n int) error { done <- n; return nil }),
			imports.Handle(func(_ context.Context, _ int64, n int) error { done <- n; return nil }),
		},
		// A finished job whose save got no reply is tried again for as long as Grace.
		Worker:     Worker{Concurrency: 2, Interval: 20 * time.Millisecond, Grace: time.Second},
		Dispatcher: Dispatcher{Interval: 20 * time.Millisecond},
		Scheduler:  Scheduler{Dynamic: true, Interval: 20 * time.Millisecond},
	}
	var mu sync.Mutex
	failed := map[string]bool{}
	ctx := report.WithSubscriber(shortLimits(t, 300*time.Millisecond, 600*time.Millisecond), "test", func(_ context.Context, e report.Event) {
		mu.Lock()
		defer mu.Unlock()
		failed[e.Fields["operation"]] = true
	})
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	stopped := make(chan error, 1)
	go func() { stopped <- runtime.Run(ctx, frozen) }()
	enqueue := func(n int) {
		t.Helper()
		enqueueOne(t, db, mails, n)
		enqueueOne(t, db, imports, n+1)
	}
	receive := func(want ...int) {
		t.Helper()
		var got []int
		for range want {
			select {
			case n := <-done:
				got = append(got, n)
			case <-time.After(15 * time.Second):
				t.Fatalf("got jobs %v, want %v", got, want)
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("got jobs %v, want %v", got, want)
		}
	}
	enqueue(1)
	receive(1, 2)
	// A job whose result isn't saved would rightly run again.
	for _, q := range []Queue[int]{mails, imports} {
		waitUntilSaved(t, db, q)
	}
	proxy.Freeze()
	enqueue(3)
	deadline := time.Now().Add(10 * time.Second)
	for {
		mu.Lock()
		all := failed["poll"] && failed["dispatch"] && failed["schedule_read"]
		mu.Unlock()
		if all {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("still waiting for a silent database, only %v gave up", failed)
		}
		time.Sleep(10 * time.Millisecond)
	}
	proxy.Heal()
	finishAfterSilence(t, db, done, 3, 4)
	proxy.Freeze()
	stop()
	within(t, 20*time.Second, "stopping", func() {
		check(t, <-stopped)
		if err := pg.ClosePool(raw, time.Second); err != nil && !errors.Is(err, pg.ErrPoolBusy) {
			t.Error(err)
		}
	})
}

// finishAfterSilence waits until every job has run and is saved. While the database recovers,
// a claim or a result can be stored without its worker hearing of it. Such a job waits a
// minute for its claim to run out, and can run twice. End those claims early.
func finishAfterSilence(t *testing.T, db record.DB, done <-chan int, want ...int) {
	t.Helper()
	ran := map[int]bool{}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		for len(done) > 0 {
			ran[<-done] = true
		}
		missing := slices.DeleteFunc(slices.Clone(want), func(n int) bool { return ran[n] })
		var left int
		check(t, record.ScanRow(t.Context(), db, "SELECT count(*) FROM grail_jobs.pending", nil, &left))
		if len(missing) == 0 && left == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("jobs %v never ran, %d aren't saved", missing, left)
		}
		_, err := db.Exec(t.Context(), `UPDATE grail_jobs.pending SET available_at=now()
 WHERE claim_token IS NOT NULL AND claimed_at < now()-interval '3 seconds' AND available_at > now()`)
		check(t, err)
	}
}

// The limit covers the claim, not the job that shares its transaction.
func TestLongJobOutlivesClaimLimit(t *testing.T) {
	t.Parallel()
	const lane Queue[int] = "lane"
	db := pg.Wrap(pgtest.Postgres(t, Migrations()))
	ctx := shortLimits(t, 150*time.Millisecond, 5*time.Second)
	var ran int
	h := lane.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, _ int) error {
		ran++
		time.Sleep(400 * time.Millisecond)
		_, err := tx.Exec(ctx, "SELECT 1")
		return errors.Join(err, ctx.Err())
	})
	single, err := h.Poll(db)
	check(t, err)
	several, err := Select(db, nil, h)
	check(t, err)
	for i, poll := range []Poll{single, several} {
		enqueueOne(t, db, lane, i)
		worked, pollErr := poll(ctx)
		check(t, pollErr)
		if !worked || ran != i+1 {
			t.Fatalf("worked %v, ran %d", worked, ran)
		}
	}
	stats, err := lane.Stats(t.Context(), db)
	check(t, err)
	if stats != (Stats{}) {
		t.Fatalf("the jobs didn't commit: %+v", stats)
	}
}

// Saving a job's result has a limit of its own, and an unsaved job runs again.
func TestSilenceAfterHandler(t *testing.T) {
	t.Parallel()
	const lane Queue[int] = "lane"
	db, frozen, _, proxy := silentQueue(t, 2)
	enqueueOne(t, db, lane, 1)
	var runs atomic.Int32
	poll, err := lane.HandleTx(func(context.Context, record.Tx, int64, int) error {
		if runs.Add(1) == 1 {
			proxy.Freeze()
		}
		return nil
	}).Poll(frozen)
	check(t, err)
	ctx := shortLimits(t, 300*time.Millisecond, 300*time.Millisecond)
	within(t, 15*time.Second, "the poll", func() {
		if _, err := poll(ctx); err == nil {
			t.Error("saved without an answer")
		}
	})
	proxy.Heal()
	check(t, record.ScanRow(t.Context(), db, "UPDATE grail_jobs.pending SET available_at=now() RETURNING 1", nil, new(int)))
	for deadline := time.Now().Add(10 * time.Second); runs.Load() < 2; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the job didn't come back")
		}
		_, _ = poll(t.Context())
	}
}

func TestClaimWaitsForConnection(t *testing.T) {
	t.Parallel()
	const lane Queue[int] = "lane"
	_, pool, raw, _ := silentQueue(t, 1)
	busy, err := raw.Acquire(t.Context())
	check(t, err)
	defer busy.Release()
	handler := func(context.Context, int64, int) error { t.Error("ran without a claim"); return nil }
	single, err := lane.Handle(handler).Poll(pool)
	check(t, err)
	several, err := Select(pool, nil, lane.Handle(handler))
	check(t, err)
	callbacks, err := BatchCallbacks(pool)
	check(t, err)
	for _, poll := range []Poll{single, several, callbacks} {
		_, err := poll(shortLimits(t, 100*time.Millisecond, time.Second))
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "no transaction started in 100ms") {
			t.Error(err)
		}
	}
}

// muteCommit holds back the answer to the next COMMIT, which the server still carries out.
type muteCommit struct {
	proxy *testcases.Proxy
	armed atomic.Bool
}

func (m *muteCommit) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if strings.EqualFold(q.SQL, "commit") && m.armed.CompareAndSwap(true, false) {
		m.proxy.Mute()
	}
	return ctx
}

func (m *muteCommit) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// A claim whose commit gets no answer may stand. Nobody runs it until it expires.
func TestClaimWithoutReply(t *testing.T) {
	t.Parallel()
	const lane Queue[int] = "lane"
	ran := 0
	h := lane.Handle(func(context.Context, int64, int) error { ran++; return nil })
	for name, build := range map[string]func(record.DB) (Poll, error){
		"single":  h.Poll,
		"several": func(db record.DB) (Poll, error) { return Select(db, nil, h) },
	} {
		direct := pgtest.Postgres(t, Migrations())
		db := pg.Wrap(direct)
		mute := new(muteCommit)
		raw, proxy := pgproxy.Open(t, direct, func(cfg *pgxpool.Config) { cfg.ConnConfig.Tracer = mute })
		mute.proxy = proxy
		enqueueOne(t, db, lane, 1)
		poll, err := build(pg.Wrap(raw))
		check(t, err)
		mute.armed.Store(true)
		within(t, 15*time.Second, name, func() {
			if _, pollErr := poll(shortLimits(t, 300*time.Millisecond, time.Second)); !errors.Is(pollErr, context.DeadlineExceeded) {
				t.Errorf("%s: %v", name, pollErr)
			}
		})
		proxy.Heal()
		stats, err := lane.Stats(t.Context(), db)
		check(t, err)
		if ran != 0 || stats.Claimed != 1 {
			t.Fatalf("%s: ran %d times with %+v", name, ran, stats)
		}
		if worked, pollErr := poll(t.Context()); worked || pollErr != nil {
			t.Fatalf("%s: somebody took a live claim: %v", name, pollErr)
		}
		_, err = direct.Exec(t.Context(), "UPDATE grail_jobs.pending SET available_at=now()")
		check(t, err)
		if worked, err := poll(t.Context()); !worked || err != nil || ran != 1 {
			t.Fatalf("%s: worked %v, ran %d, %v", name, worked, ran, err)
		}
		ran = 0
		raw.Close()
	}
}

// A batch's callbacks have a limit too, and are enqueued once the database answers.
func TestSilenceDuringBatchCallback(t *testing.T) {
	t.Parallel()
	const done Queue[BatchResult] = "done"
	db, frozen, _, proxy := silentQueue(t, 2)
	_, err := StartBatch(t.Context(), db, BatchOptions{OnFinish: BatchCallback{Queue: done, RequireProducer: true}}, nil)
	check(t, err)
	hooks := 0
	poll, err := BatchCallbacks(frozen, ForCallbacks(Producer[BatchResult]{Queue: done, AroundEnqueue: func(ctx context.Context, _ record.Tx, _ *Entry[BatchResult], next Next) error {
		if hooks++; hooks == 1 {
			proxy.Freeze()
		}
		return next(ctx)
	}}))
	check(t, err)
	within(t, 15*time.Second, "the poll", func() {
		if _, err := poll(shortLimits(t, 300*time.Millisecond, 300*time.Millisecond)); !errors.Is(err, context.DeadlineExceeded) {
			t.Error(err)
		}
	})
	proxy.Heal()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		_, _ = poll(t.Context())
		stats, err := done.Stats(t.Context(), db)
		check(t, err)
		if stats.Ready == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no callback: %+v", stats)
		}
	}
}

// One batch whose hook never answers must not keep the others waiting.
func TestStuckBatchCallbackLetsOthersFinish(t *testing.T) {
	t.Parallel()
	t.Run("error", func(t *testing.T) { t.Parallel(); stuckBatchCallback(t, false) })
	t.Run("panic", func(t *testing.T) { t.Parallel(); stuckBatchCallback(t, true) })
}

func stuckBatchCallback(t *testing.T, panics bool) {
	t.Helper()
	const stuck, done Queue[BatchResult] = "stuck", "done"
	raw := pgtest.Postgres(t, Migrations())
	db := pg.Wrap(raw)
	var ids []BatchID
	for _, q := range []Queue[BatchResult]{stuck, done} {
		id, err := StartBatch(t.Context(), db, BatchOptions{OnFinish: BatchCallback{Queue: q, RequireProducer: true}}, nil)
		check(t, err)
		ids = append(ids, id)
	}
	hooks := 0
	poll, err := BatchCallbacks(db, ForCallbacks(Producer[BatchResult]{Queue: stuck, AroundEnqueue: func(ctx context.Context, _ record.Tx, _ *Entry[BatchResult], _ Next) error {
		hooks++
		<-ctx.Done()
		if panics {
			panic("gave up")
		}
		return ctx.Err()
	}}), ForCallbacks(Producer[BatchResult]{Queue: done}))
	check(t, err)
	worked, err := poll(shortLimits(t, 5*time.Second, 300*time.Millisecond))
	if worked || !errors.Is(err, context.DeadlineExceeded) {
		t.Error(worked, err)
	}
	// Only the hook above should run out of time. The next batch gets enough on a busy machine.
	worked, err = poll(shortLimits(t, 10*time.Second, 10*time.Second))
	if !worked || err != nil || hooks != 1 {
		t.Errorf("the next batch: worked %v, %v, %d hooks", worked, err, hooks)
	}
	var code string
	check(t, raw.QueryRow(t.Context(), "SELECT callback_error FROM grail_jobs.batches WHERE id=$1 AND finished_at IS NULL", ids[0]).Scan(&code))
	stats, err := done.Stats(t.Context(), db)
	check(t, err)
	if code != "57014" || stats.Ready != 1 {
		t.Errorf("code %s, %+v", code, stats)
	}
	// A worker that is stopping doesn't blame the batch.
	_, err = raw.Exec(t.Context(), "UPDATE grail_jobs.batches SET callback_attempt=NULL,callback_error=NULL WHERE id=$1", ids[0])
	check(t, err)
	stopping, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, err := poll(stopping); err == nil {
		t.Error("the hook answered")
	}
	var untouched bool
	check(t, raw.QueryRow(t.Context(), "SELECT callback_attempt IS NULL FROM grail_jobs.batches WHERE id=$1", ids[0]).Scan(&untouched))
	if !untouched {
		t.Error("a stopping worker used up an attempt")
	}
}

// A database that is slow before any hook runs says nothing against the batch.
func TestSlowDatabaseUsesNoCallbackAttempt(t *testing.T) {
	t.Parallel()
	const done Queue[BatchResult] = "done"
	raw := pgtest.Postgres(t, Migrations())
	db := pg.Wrap(raw)
	_, err := raw.Exec(t.Context(), `CREATE FUNCTION slow() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_sleep(5); RETURN new; END $$;
 CREATE TRIGGER slow BEFORE UPDATE OF finished_at ON grail_jobs.batches FOR EACH ROW EXECUTE FUNCTION slow()`)
	check(t, err)
	_, err = StartBatch(t.Context(), db, BatchOptions{OnFinish: BatchCallback{Queue: done, RequireProducer: true}}, nil)
	check(t, err)
	poll, err := BatchCallbacks(db, ForCallbacks(Producer[BatchResult]{Queue: done, AroundEnqueue: func(context.Context, record.Tx, *Entry[BatchResult], Next) error {
		t.Error("ran the hook")
		return nil
	}}))
	check(t, err)
	if _, pollErr := poll(shortLimits(t, 5*time.Second, 300*time.Millisecond)); !errors.Is(pollErr, context.DeadlineExceeded) {
		t.Error(pollErr)
	}
	var untouched bool
	check(t, raw.QueryRow(t.Context(), "SELECT callback_attempt IS NULL AND callback_error IS NULL FROM grail_jobs.batches").Scan(&untouched))
	if !untouched {
		t.Error("counted an attempt")
	}
}

// In a caller's transaction, commit callbacks run after the poll has returned.
func TestStopContextInCallersTransaction(t *testing.T) {
	t.Parallel()
	const lane Queue[int] = "lane"
	db := pg.Wrap(pgtest.Postgres(t, Migrations()))
	enqueueOne(t, db, lane, 1)
	failure := errors.New("no")
	var called bool
	r := Runner[int]{Queue: lane, Rules: []Rule[int]{{Discard: true, Match: func(err error) bool { return errors.Is(err, failure) }}},
		OnStop: func(ctx context.Context, tx record.Tx, _ *int, _ Stop) error {
			return tx.AfterCommit(func() {
				called = true
				if ctx.Err() != nil {
					t.Error("the callback's context has ended:", context.Cause(ctx))
				}
			})
		}}
	check(t, db.Transaction(t.Context(), func(tx record.Tx) error {
		poll, err := r.HandleTx(func(context.Context, record.Tx, int64, int) error { return failure }).Poll(tx)
		check(t, err)
		_, _ = poll(t.Context())
		return nil
	}))
	if !called {
		t.Fatal("no callback")
	}
}

// countingContext never ends, and counts the contexts still registered with it.
type countingContext struct {
	done chan struct{}
	live atomic.Int64
}

func (*countingContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c *countingContext) Done() <-chan struct{}     { return c.done }
func (*countingContext) Err() error                  { return nil }
func (*countingContext) Value(any) any               { return nil }
func (c *countingContext) AfterFunc(func()) func() bool {
	c.live.Add(1)
	return sync.OnceValue(func() bool { c.live.Add(-1); return true })
}

// A service can poll in its own transactions for as long as it lives.
func TestPollsInCallersTransactionLeaveNothing(t *testing.T) {
	t.Parallel()
	const lane Queue[int] = "lane"
	db := pg.Wrap(pgtest.Postgres(t, Migrations()))
	ctx := &countingContext{done: make(chan struct{})}
	h := lane.HandleTx(func(context.Context, record.Tx, int64, int) error { return nil })
	for i := range 3 {
		enqueueOne(t, db, lane, i)
		check(t, db.Transaction(t.Context(), func(tx record.Tx) error {
			poll, err := h.Poll(tx)
			check(t, err)
			worked, err := poll(ctx)
			if !worked {
				t.Error("no job")
			}
			return err
		}))
	}
	if n := ctx.live.Load(); n != 0 {
		t.Fatalf("%d contexts are left", n)
	}
}

// A limit that passes while its timer is still about to fire counts as passed, and the time
// after a handler counts once.
func TestClaimLimitEdges(t *testing.T) {
	t.Parallel()
	_, err := limitClaim(shortLimits(t, time.Hour, time.Minute), nil, func(ctx context.Context, l *claimLimit) (int, error) {
		check(t, l.run(ctx, func() error {
			l.start(time.Second)
			return l.run(ctx, func() error { return nil })
		}))
		if l.after != time.Minute {
			t.Errorf("limit of %v", l.after)
		}
		first := l.timer
		check(t, l.run(ctx, func() error { l.start(time.Second); return nil }))
		if l.after != time.Second || l.timer == first {
			t.Error("the outer step restarted the limit")
		}
		l.timer.Stop() // As if it had fired without having run.
		return 0, l.run(ctx, func() error { t.Error("ran too late"); return nil })
	})
	var timeout *timeoutError
	if !errors.As(err, &timeout) {
		t.Error(err)
	}
}
