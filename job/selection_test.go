package job

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestSelectionPatterns(t *testing.T) {
	t.Parallel()
	var handlers []Handler
	for _, q := range []Queue[int]{"b2", "b1", "a", "100%_x", "1000ax"} {
		handlers = append(handlers, Runner[int]{Queue: q}.Handle(func(context.Context, int64, int) error { return nil }))
	}
	s, err := selectQueues([]string{" b* ", "a", "b1", "100%_*"}, handlers)
	check(t, err)
	if s.global || !slices.Equal(s.names, []string{"b1", "b2", "a", "100%_x"}) {
		t.Fatal(s.names)
	}
	s, err = selectQueues([]string{"b2", "*"}, handlers)
	check(t, err)
	if !s.global || len(s.names) != len(handlers) {
		t.Fatal(s.names)
	}
	for _, p := range []string{"", "missing", "b*1", "b**"} {
		if _, err := selectQueues([]string{p}, handlers); err == nil {
			t.Fatal(p)
		}
	}
	for _, bad := range []Handler{handlers[0], {}, Runner[int]{Queue: "c"}.Handle(nil), Runner[int]{Queue: "d", DispatchBatchSize: -1}.Handle(func(context.Context, int64, int) error { return nil })} {
		if _, err := selectQueues(nil, append(handlers, bad)); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestSelectedClaims(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cfg := db.Config()
	cfg.MinConns = 0
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	check(t, err)
	defer pool.Close()
	a, b := Queue[int]("a"), Queue[string]("b")
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		check(t, Queue[string]("unknown").EnqueueWith(ctx, pg.WrapTx(tx), "leave", Options{Priority: -100}))
		check(t, a.Enqueue(ctx, pg.WrapTx(tx), 1))
		check(t, b.Enqueue(ctx, pg.WrapTx(tx), "tie"))
		check(t, b.EnqueueWith(ctx, pg.WrapTx(tx), "urgent", Options{Priority: -10}))
		check(t, a.Enqueue(ctx, pg.WrapTx(tx), 2))
		return b.EnqueueWith(ctx, pg.WrapTx(tx), "later", Options{Priority: 5})
	}))
	var got []any
	handlers := []Handler{
		Runner[int]{Queue: a}.HandleTx(func(ctx context.Context, tx record.Tx, id int64, v int) error { got = append(got, v); return nil }),
		Runner[string]{Queue: b}.Handle(func(ctx context.Context, id int64, v string) error { got = append(got, v); return pool.Ping(ctx) }),
	}
	all, err := Select(pg.Wrap(pool), nil, handlers...)
	check(t, err)
	ordered, err := Select(pg.Wrap(pool), []string{"b*", "a"}, handlers...)
	check(t, err)
	run := func(p Poll, want any) {
		t.Helper()
		worked, pErr := p(ctx)
		check(t, pErr)
		if !worked || got[len(got)-1] != want {
			t.Fatal(want, got)
		}
	}
	run(all, "urgent")
	run(all, 1)
	check(t, b.Pause(ctx, pg.Wrap(db)))
	run(all, 2)
	if worked, orderedErr := ordered(ctx); worked || orderedErr != nil {
		t.Fatal("ordered poll ignored pause", worked, orderedErr)
	}
	check(t, b.Resume(ctx, pg.Wrap(db)))
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return a.EnqueueWith(ctx, pg.WrapTx(tx), 3, Options{Priority: -50})
	}))
	run(ordered, "tie")
	run(ordered, "later")
	run(all, 3)
	if worked, allErr := all(ctx); worked || allErr != nil {
		t.Fatal(worked, allErr)
	}
	stats, err := Queue[any]("unknown").Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Ready != 1 {
		t.Fatal(stats)
	}
}

func TestSelectedSkipLockedAndRollback(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	a, b := Queue[int]("a"), Queue[int]("b")
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		check(t, a.Enqueue(ctx, pg.WrapTx(tx), 1))
		return b.Enqueue(ctx, pg.WrapTx(tx), 2)
	}))
	var poll Poll
	var visited []int
	handle := func(ctx context.Context, tx record.Tx, id int64, v int) error {
		visited = append(visited, v)
		if v == 2 {
			return nil
		}
		worked, err := poll(ctx)
		if err != nil {
			return err
		}
		if !worked {
			return errors.New("locked unrelated job")
		}
		if err := a.Pause(ctx, tx); err != nil {
			return err
		}
		return pgx.ErrNoRows
	}
	discard := Rule[int]{Discard: true, Match: func(err error) bool { return errors.Is(err, pgx.ErrNoRows) }}
	var err error
	poll, err = Select(pg.Wrap(db), []string{"*"}, Runner[int]{Queue: a, Rules: []Rule[int]{discard}}.HandleTx(handle), Runner[int]{Queue: b}.HandleTx(handle))
	check(t, err)
	check(t, Worker{Queues: []Poll{poll}}.Drain(ctx))
	if !slices.Equal(visited, []int{1, 2}) {
		t.Fatal(visited)
	}
	var empty bool
	check(t, db.QueryRow(ctx, "select not exists(select from grail_jobs.pauses) and not exists(select from grail_jobs.pending)").Scan(&empty))
	if !empty {
		t.Fatal("handler writes survived rollback or discarded job retained")
	}
}

func TestSelectedDispatchProgress(t *testing.T) {
	t.Parallel()
	for _, patterns := range [][]string{nil, {"first", "second"}} {
		db := testdb.Postgres(t, Migrations())
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		const q Queue[int] = "first"
		check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			opt := Options{Concurrency: Concurrency{Key: "busy"}}
			check(t, q.EnqueueWith(ctx, pg.WrapTx(tx), 1, opt))
			opt.At = time.Now().Add(time.Hour)
			check(t, q.EnqueueWith(ctx, pg.WrapTx(tx), 2, opt))
			opt.Concurrency.Key = "free"
			return q.EnqueueWith(ctx, pg.WrapTx(tx), 3, opt)
		}))
		_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=CASE WHEN slot IS NULL THEN now() ELSE now()+interval '1 minute' END")
		check(t, err)
		var got int
		handle := func(ctx context.Context, id int64, v int) error { got = v; return nil }
		poll, err := Select(pg.Wrap(db), patterns, Runner[int]{Queue: q, DispatchBatchSize: 1}.Handle(handle), Runner[int]{Queue: "second"}.Handle(handle))
		check(t, err)
		worked, err := poll(ctx)
		check(t, err)
		if !worked || got != 3 {
			t.Fatal(patterns, worked, got)
		}
	}
}

func TestHandlerCommitBoundary(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "post_commit"
	check(t, pg.Wrap(db).Transaction(ctx, func(tx record.Tx) error { return q.EnqueueAll(ctx, tx, []int{1, 2}) }))
	failure := errors.New("handler failed")
	var events []string
	r := Runner[int]{Queue: q, Rules: []Rule[int]{{Name: "terminal", Attempts: 1, Match: func(err error) bool { return errors.Is(err, failure) }}},
		OnStop: func(ctx context.Context, tx record.Tx, _ *int, stop Stop) error {
			return tx.AfterCommit(func() {
				stats, err := q.Stats(ctx, pg.Wrap(db))
				check(t, err)
				if stats.Failed != 1 {
					t.Error(stats)
				}
				events = append(events, "parked")
			})
		}}
	poll, err := Select(pg.Wrap(db), nil, r.HandleTx(func(ctx context.Context, tx record.Tx, id int64, v int) error {
		check(t, tx.AfterRollback(func() { events = append(events, "undone") }))
		check(t, tx.AfterCommit(func() {
			stats, err := q.Stats(ctx, pg.Wrap(db))
			check(t, err)
			if stats.Ready != 1 || stats.Claimed != 0 {
				t.Error(stats)
			}
			events = append(events, "acknowledged")
		}))
		if v == 2 {
			return failure
		}
		return nil
	}))
	check(t, err)
	for _, want := range []error{nil, failure} {
		worked, err := poll(ctx)
		if !worked || !errors.Is(err, want) {
			t.Fatal(worked, err)
		}
	}
	if !slices.Equal(events, []string{"acknowledged", "undone", "parked"}) {
		t.Fatal(events)
	}
}

func TestAttemptCallbackPanic(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	for _, mode := range []string{"commit", "selected", "rollback", "external_stop"} {
		t.Run(mode, func(t *testing.T) {
			observed, events := captureEvents(t)
			reg := &registration{id: 42}
			ctx := context.WithValue(observed, registrationKey{}, reg)
			q := Queue[int](mode)
			check(t, pg.Wrap(db).Transaction(ctx, func(tx record.Tx) error { return q.Enqueue(ctx, tx, 1) }))
			fail := errors.New("failed")
			hook := func() { panic("callback") }
			handler := func(ctx context.Context, tx record.Tx, _ int64, _ int) error {
				if mode == "rollback" {
					check(t, tx.AfterRollback(hook))
					return fail
				}
				return tx.AfterCommit(hook)
			}
			poll := func(ctx context.Context) (bool, error) { return pollOne(ctx, db, q.HandleTx(handler)) }
			want := Completed
			if mode == "selected" {
				var err error
				poll, err = Select(pg.Wrap(db), nil, Runner[int]{Queue: q}.HandleTx(handler))
				check(t, err)
			}
			if mode == "rollback" {
				want = Interrupted
			}
			if mode == "external_stop" {
				want = Failed
				runner := Runner[int]{Queue: q, Rules: []Rule[int]{{Name: "park", Attempts: 1, Match: func(error) bool { return true }}},
					OnStop: func(ctx context.Context, tx record.Tx, _ *int, stop Stop) error { return tx.AfterCommit(hook) }}
				poll = func(ctx context.Context) (bool, error) {
					return pollOne(ctx, db, runner.Handle(func(context.Context, int64, int) error { return fail }))
				}
			}
			func() {
				defer func() {
					if v := recover(); v != "callback" {
						t.Fatalf("panic = %v", v)
					}
				}()
				_, _ = poll(ctx)
			}()
			if reg.active.Load() != 0 {
				t.Errorf("leaked %d active attempts", reg.active.Load())
			}
			stats, err := q.Stats(ctx, pg.Wrap(db))
			check(t, err)
			// A panic can end the process, so nothing is released. The claim runs out.
			if stats.Ready != 0 || (stats.Claimed == 1) != (want == Interrupted) || (stats.Failed == 1) != (want == Failed) {
				t.Fatal(stats)
			}
			checkKinds(t, *events, Enqueue, Claim, Started, want)
		})
	}
}

func TestWorkerStopsAfterCommittedCallbackPanic(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	observed, events := captureEvents(t)
	ctx, cancel := context.WithTimeout(observed, 5*time.Second)
	defer cancel()
	q := Queue[int]("display")
	check(t, pg.Wrap(db).Transaction(ctx, func(tx record.Tx) error { return q.EnqueueAll(ctx, tx, []int{1, 2}) }))
	h := Runner[int]{Queue: q}.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, _ int) error {
		return tx.AfterCommit(func() { panic("display offline") })
	})
	poll, err := Select(pg.Wrap(db), nil, h)
	check(t, err)
	worker := Worker{Queues: []Poll{poll}}
	if runErr := worker.Run(ctx); runErr == nil || !strings.Contains(runErr.Error(), "display offline") {
		t.Fatal(runErr)
	}
	checkKinds(t, *events, EnqueueAll, Claim, Started, Completed, Polling, ThreadError)
	if (*events)[3].Err != nil || (*events)[4].Err == nil {
		t.Fatal(*events)
	}
	stats, err := q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Ready != 1 || stats.Claimed != 0 || stats.Failed != 0 {
		t.Fatal(stats)
	}
	worked, err := pollOne(ctx, db, q.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, v int) error {
		if v != 2 {
			t.Fatal("replayed acknowledged work", v)
		}
		return nil
	}))
	check(t, err)
	if !worked {
		t.Fatal("lost subsequent job")
	}
}

func TestQueueRegistration(t *testing.T) {
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())

	t.Run("producer", func(t *testing.T) {
		const notices Queue[BatchResult] = "notices"
		missing := notices.WithEnqueueHook(nil)
		if submitErr := missing.Submit(ctx, pg.Wrap(db), BatchResult{}); submitErr == nil {
			t.Fatal("explicit nil hook submitted a job")
		}
		if scheduleErr := (Scheduler{Producers: []ScheduledProducer{missing.Scheduled()}}).Check(); scheduleErr == nil {
			t.Fatal("explicit nil hook accepted for a recurring job")
		}
		if poll, pollErr := BatchCallbacks(pg.Wrap(db), ForCallbacks(missing)); poll != nil || pollErr == nil {
			t.Fatal("explicit nil hook accepted for a batch callback", pollErr)
		}

		// A producer with only a queue deliberately passes the payload through.
		producer := Producer[BatchResult]{Queue: notices}
		check(t, (Scheduler{Producers: []ScheduledProducer{producer.Scheduled()}}).Check())
		id, startErr := StartBatch(ctx, pg.Wrap(db), BatchOptions{OnFinish: BatchCallback{Queue: notices, RequireProducer: true}}, nil)
		check(t, startErr)
		if poll, dbErr := BatchCallbacks(nil, ForCallbacks(producer)); poll != nil || dbErr == nil {
			t.Fatal("missing database", dbErr)
		}
		var emptyPool *pgxpool.Pool
		if poll, dbErr := BatchCallbacks(pg.Wrap(emptyPool), ForCallbacks(producer)); poll != nil || dbErr == nil {
			t.Fatal("typed nil pool", dbErr)
		}
		callbacks, callbackErr := BatchCallbacks(pg.Wrap(db), ForCallbacks(producer))
		check(t, callbackErr)
		if worked, pollErr := callbacks(ctx); !worked || pollErr != nil {
			t.Fatal("callback missing", worked, pollErr)
		}
		var result BatchResult
		deliver, registrationErr := notices.Handle(func(_ context.Context, _ int64, value BatchResult) error {
			result = value
			return nil
		}).Poll(pg.Wrap(db))
		check(t, registrationErr)
		if worked, pollErr := deliver(ctx); !worked || pollErr != nil || result.ID != id {
			t.Fatal("callback lost its original batch", worked, pollErr, result)
		}
	})
	const inventory Queue[int] = "inventory"
	const notify Queue[string] = "notify"
	var sent string
	send := func(_ context.Context, _ int64, name string) error { sent = name; return nil }
	for _, h := range []Handler{
		{}, notify.Handle(nil), inventory.HandleTx(nil), Queue[string]("").Handle(send), Queue[string]("bad*").Handle(send),
		Runner[string]{Queue: notify, Rules: []Rule[string]{{}}}.Handle(send),
		Runner[string]{Queue: notify, Rules: []Rule[string]{{Name: "offline", Match: func(error) bool { return true }, Queue: "retry*"}}}.Handle(send),
		Runner[string]{Queue: notify, Resume: &ResumePolicy[string]{Queue: " invalid"}}.Handle(send),
		Runner[string]{Queue: notify, Resume: &ResumePolicy[string]{MaxResumptions: -1}}.Handle(send),
		Runner[string]{Queue: notify, DispatchBatchSize: -1}.Handle(send),
	} {
		if poll, err := h.Poll(pg.Wrap(db)); err == nil || poll != nil {
			t.Fatal("invalid registration", err)
		}
	}
	if poll, err := notify.Handle(send).Poll(nil); err == nil || poll != nil {
		t.Fatal("missing database", err)
	}
	notifyPoll, err := notify.Handle(send).Poll(pg.Wrap(db))
	check(t, err)
	reserve, err := inventory.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, n int) error {
		if n != 5 {
			return errors.New("unexpected amount")
		}
		return notify.Enqueue(ctx, tx, "reserved")
	}).Poll(pg.Wrap(db))
	check(t, err)
	abort := errors.New("cancel")
	err = pg.Wrap(db).Transaction(ctx, func(tx record.Tx) error {
		// Enqueue must require a transaction even though Submit accepts a pool.
		var enqueue func(context.Context, record.Tx, int) error = inventory.Enqueue
		if enqueueErr := enqueue(ctx, tx, 8); enqueueErr != nil {
			return enqueueErr
		}
		if submitErr := inventory.Submit(ctx, tx, 9); submitErr != nil {
			return submitErr
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	if worked, err := reserve(ctx); worked || err != nil {
		t.Fatal("job escaped rollback", worked, err)
	}
	check(t, inventory.SubmitWith(ctx, pg.Wrap(db), 8, Options{At: time.Now().Add(time.Hour)}))
	if worked, err := reserve(ctx); worked || err != nil {
		t.Fatal("scheduled job ran early", worked, err)
	}
	check(t, inventory.Submit(ctx, pg.Wrap(db), 7))
	check(t, inventory.SubmitWith(ctx, pg.Wrap(db), 5, Options{Priority: -1}))
	for _, poll := range []Poll{reserve, notifyPoll} {
		if worked, err := poll(ctx); !worked || err != nil {
			t.Fatal("missing work", worked, err)
		}
	}
	if sent != "reserved" {
		t.Fatal(sent)
	}
}

func pollOne(ctx context.Context, db pg.DB, h Handler) (bool, error) {
	return pollRecord(ctx, pg.Wrap(db), h)
}
func pollRecord(ctx context.Context, db record.DB, h Handler) (bool, error) {
	poll, err := h.Poll(db)
	if err != nil {
		return false, err
	}
	return poll(ctx)
}

func TestSingleHandlerRegistration(t *testing.T) {
	const q Queue[int] = "reports"
	send := q.Handle(func(context.Context, int64, int) error { return nil })
	write := q.HandleTx(func(context.Context, record.Tx, int64, int) error { return nil })
	var conn *pgx.Conn
	var pool *pgxpool.Pool
	for _, db := range []pg.DB{nil, conn, pool} {
		if poll, err := write.Poll(pg.Wrap(db)); poll != nil || err == nil {
			t.Fatalf("accepted nil %T", db)
		}
	}
	var live pgx.Conn
	if poll, err := send.Poll(pg.Wrap(&live)); poll != nil || err == nil {
		t.Fatal("external handler accepted a connection")
	}
	if poll, err := write.Poll(pg.Wrap(&live)); poll == nil || err != nil {
		t.Fatal("transactional handler rejected a connection", err)
	}
}
