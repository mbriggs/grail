package job

import (
	"context"
	"encoding/json/v2"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	pgtest "github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

type engine struct {
	name    string
	open    func(testing.TB) record.DB
	overdue string // Makes every recurring task due.
}

func engines() []engine {
	return []engine{
		{"postgres", func(t testing.TB) record.DB { return pg.Wrap(pgtest.Postgres(t, Migrations())) },
			"UPDATE grail_jobs.recurring_tasks SET next_at=now()-interval '1 second'"},
		{"sqlite", func(t testing.TB) record.DB { return sqlite.Wrap(testdb.SQLite(t, SQLiteMigrations())) },
			"UPDATE grail_jobs_recurring_tasks SET next_at=1000"},
	}
}

func eachEngine(t *testing.T, run func(*testing.T, engine, record.DB)) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			t.Parallel()
			run(t, e, e.open(t))
		})
	}
}

// One set of declarations must work on whichever database it receives.
func TestEnginesShareRuntime(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, e engine, db record.DB) {
		ctx := t.Context()
		const counts Queue[int] = "counts"
		const notes Queue[BatchNotification[string]] = "notes"
		task, err := Recurring("hourly", "@every 1h", counts, 8, Options{Concurrency: Concurrency{Key: "count"}})
		check(t, err)
		callback, err := Callback(notes, "warehouse", Options{})
		check(t, err)
		callback.RequireProducer = true
		var seen []int
		var note BatchNotification[string]
		var hooked int
		producer := notes.WithEnqueueHook(func(ctx context.Context, _ record.Tx, _ *Entry[BatchNotification[string]], next Next) error {
			hooked++
			return next(ctx)
		})
		scheduled := counts.WithEnqueueHook(func(ctx context.Context, _ record.Tx, _ *Entry[int], next Next) error {
			hooked++
			return next(ctx)
		})
		runtime := Runtime{
			Scheduler: Scheduler{Static: []Task{task}, Producers: []ScheduledProducer{scheduled.Scheduled()}},
			Callbacks: []CallbackProducer{ForCallbacks(producer)},
			Handlers: []Handler{
				counts.HandleTx(func(_ context.Context, tx record.Tx, _ int64, n int) error {
					return tx.AfterCommit(func() { seen = append(seen, n) })
				}),
				notes.Handle(func(_ context.Context, _ int64, n BatchNotification[string]) error { note = n; return nil }),
			},
		}
		check(t, runtime.Check(db))
		id, err := StartBatch(ctx, db, BatchOptions{OnFinish: callback}, func(tx record.Tx, id BatchID) error {
			return counts.EnqueueAllWith(ctx, tx, []int{3, 4}, Options{Batch: id})
		})
		check(t, err)
		check(t, runtime.Drain(ctx, db))
		slices.Sort(seen)
		if !slices.Equal(seen, []int{3, 4}) || note.ID != id || note.Arguments != "warehouse" || hooked != 1 {
			t.Fatal(seen, note, hooked)
		}
		_, err = db.Exec(ctx, e.overdue)
		check(t, err)
		check(t, runtime.Drain(ctx, db))
		if len(seen) != 3 || seen[2] != 8 || hooked != 2 {
			t.Fatal(seen, hooked)
		}
	})
}

func TestEnginesSupervise(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, _ engine, db record.DB) {
		ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
		defer stop()
		const q Queue[int] = "reports"
		task, err := Recurring("hourly", "@every 1h", q, 1, Options{})
		check(t, err)
		poll, err := q.Handle(func(context.Context, int64, int) error { stop(); return nil }).Poll(db)
		check(t, err)
		check(t, q.Submit(ctx, db, 1))
		// Build every process before the supervisor sees a database.
		children := []Process{
			Worker{Queues: []Poll{poll}}.Process("worker"),
			Dispatcher{}.Process("dispatcher"),
			Scheduler{Static: []Task{task}}.Process("scheduler"),
		}
		check(t, Supervisor{}.Check(children...))
		check(t, Supervisor{}.Run(ctx, db, children...))
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Fatal("job did not run")
		}
		// The key is unique, so a second registration proves the first exists.
		err = db.Transaction(t.Context(), func(tx record.Tx) error { return task.Schedule(t.Context(), tx) })
		if err == nil {
			t.Fatal("startup did not synchronize the static task")
		}
	})
}

func TestEnginesFailures(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, _ engine, db record.DB) {
		ctx := t.Context()
		const q Queue[int] = "reports"
		broken := errors.New("printer offline")
		handler := Runner[int]{Queue: q, Attempts: 1}.Handle(func(context.Context, int64, int) error { return broken })
		poll, err := handler.Poll(db)
		check(t, err)
		park := func() {
			t.Helper()
			for {
				worked, pollErr := poll(ctx)
				if !worked {
					check(t, pollErr)
					return
				}
				if !errors.Is(pollErr, broken) {
					t.Fatal(pollErr)
				}
			}
		}
		check(t, db.Transaction(ctx, func(tx record.Tx) error { return q.EnqueueAll(ctx, tx, []int{1, 2, 3}) }))
		park()

		var all []Failure
		var after int64
		for {
			page, pageErr := q.Failures(ctx, db, after, 2)
			check(t, pageErr)
			if len(page) == 0 {
				break
			}
			all, after = append(all, page...), page[len(page)-1].Cursor()
		}
		if len(all) != 3 {
			t.Fatal(all)
		}
		var stored Failure
		data, err := json.Marshal(all[0])
		check(t, err)
		check(t, json.Unmarshal(data, &stored))
		if stored.ID != all[0].ID {
			t.Fatalf("%s lost the failure ID, got %+v", data, stored.ID)
		}

		// A selection that includes another engine's ID changes nothing.
		foreign := FailureID{ID: 1}
		if all[0].ID.ID != 0 {
			foreign = FailureID{JobID: 1, Generation: 1}
		}
		for _, bad := range []FailureID{{}, foreign, {ID: 1, JobID: 1, Generation: 1}} {
			for _, act := range []func(context.Context, record.DB, ...FailureID) (int64, error){q.Retry, q.Discard} {
				if n, badErr := act(ctx, db, all[0].ID, bad); n != 0 || !errors.Is(badErr, errFailureID) {
					t.Fatal(n, badErr)
				}
			}
		}
		if _, nilErr := q.Retry(ctx, nil, all[0].ID); !errors.Is(nilErr, record.ErrDialectMismatch) {
			t.Fatal(nilErr)
		}
		if _, emptyErr := Queue[int]("").Failures(ctx, db, 0, 1); emptyErr == nil {
			t.Fatal("listed failures without a queue")
		}
		var events []Event
		observed := WithObserver(ctx, func(_ context.Context, e Event) { events = append(events, e) })
		undo := errors.New("undo")
		if undone := db.Transaction(observed, func(tx record.Tx) error {
			if _, retryErr := q.Retry(observed, tx, all[0].ID); retryErr != nil {
				return retryErr
			}
			return undo
		}); !errors.Is(undone, undo) {
			t.Fatal(undone)
		}
		if len(events) != 1 || events[0].Kind != RetryFailures || events[0].Affected != 1 || !events[0].InTransaction {
			t.Fatal(events)
		}
		if n, otherErr := Queue[int]("labels").Discard(ctx, db, all[0].ID); n != 0 || otherErr != nil {
			t.Fatal(n, otherErr)
		}
		n, err := q.Retry(ctx, db, all[0].ID, all[1].ID, all[0].ID)
		check(t, err)
		if n != 2 {
			t.Fatalf("retried %d jobs, want 2 without counting the duplicate", n)
		}
		park()
		n, err = q.Discard(ctx, db, all[0].ID, all[1].ID, all[2].ID)
		check(t, err)
		if n != 1 {
			t.Fatalf("discarded %d jobs, want 1 without the two stale IDs", n)
		}
		if n, err = q.Retry(ctx, db); n != 0 || err != nil {
			t.Fatal(n, err)
		}
	})
}

func TestEnginesRetrySettings(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, _ engine, db record.DB) {
		const q Queue[int] = "reports"
		var waits []time.Duration
		ctx := WithObserver(t.Context(), func(_ context.Context, e Event) {
			if e.Kind == RetryScheduled {
				waits = append(waits, e.Wait)
			}
		})
		broken := errors.New("printer offline")
		var runs int
		runner := Runner[int]{Queue: q, Attempts: 7, Wait: time.Nanosecond}
		poll, err := runner.Handle(func(context.Context, int64, int) error { runs++; return broken }).Poll(db)
		check(t, err)
		check(t, q.Submit(ctx, db, 1))
		deadline := time.Now().Add(10 * time.Second)
		for runs < 7 && time.Now().Before(deadline) {
			if _, pollErr := poll(ctx); pollErr != nil && !errors.Is(pollErr, broken) {
				t.Fatal(pollErr)
			}
		}
		failures, err := q.Failures(ctx, db, 0, 2)
		check(t, err)
		if runs != 7 || len(failures) != 1 || failures[0].Attempts != 7 || !slices.Equal(waits, slices.Repeat([]time.Duration{time.Nanosecond}, 6)) {
			t.Fatal(runs, failures, waits)
		}
		for _, bad := range []Runner[int]{{Queue: q, Attempts: -1}, {Queue: q, Wait: -1}} {
			if _, badErr := bad.Handle(func(context.Context, int64, int) error { return nil }).Poll(db); badErr == nil {
				t.Fatalf("accepted %+v", bad)
			}
		}
	})
}

func TestDefaultBackoff(t *testing.T) {
	t.Parallel()
	var got []time.Duration
	for _, n := range []int{0, 1, 2, 3, 4, 12, 13, 64, 1 << 30} {
		got = append(got, Runner[int]{}.backoff(n))
	}
	want := []time.Duration{time.Second, time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 2048 * time.Second, time.Hour, time.Hour, time.Hour}
	if !slices.Equal(got, want) {
		t.Fatal(got)
	}
}

// SQLite must refuse settings it would otherwise silently ignore.
func TestSQLiteUnsupportedSettings(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlite.Wrap(testdb.SQLite(t, SQLiteMigrations()))
	const q Queue[int] = "reports"
	handler := Runner[int]{Queue: q, DispatchBatchSize: 10}.Handle(func(context.Context, int64, int) error { return nil })
	_, pollErr := handler.Poll(db)
	_, dispatchErr := Dispatcher{DisableConcurrencyMaintenance: true}.DispatchNext(ctx, db)
	_, tickErr := Scheduler{Concurrency: 2}.Tick(ctx, db)
	_, releaseErr := q.ReleaseBlocked(ctx, db, Concurrency{Key: "stock"})
	for name, err := range map[string]error{
		"handler":    pollErr,
		"dispatcher": dispatchErr,
		"scheduler":  tickErr,
		"release":    releaseErr,
		"runtime":    Runtime{Dispatcher: Dispatcher{DisableConcurrencyMaintenance: true}}.Check(db),
		"process":    Supervisor{}.Run(ctx, db, Scheduler{Concurrency: 2}.Process("clock")),
		"child":      ExecSupervisor{}.Run(ctx, db, Scheduler{Concurrency: 2}.Process("clock")),
	} {
		if err == nil {
			t.Errorf("%s accepted a setting SQLite does not support", name)
		}
	}
	if _, err := (Scheduler{Concurrency: 1}).Tick(ctx, db); err != nil {
		t.Error(err)
	}
	// Maintenance commits on its own, so it needs the pool.
	check(t, db.Transaction(ctx, func(tx record.Tx) error {
		if worked, err := (Dispatcher{}).BatchMaintenance(tx)(ctx); worked || err == nil {
			t.Error("batch maintenance accepted a transaction", worked)
		}
		return nil
	}))
}

// Tasks and callbacks exist before their database is known. Only PostgreSQL
// has to refuse a NUL, and it must do so before storing anything.
func TestEnginesNUL(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, e engine, db record.DB) {
		ctx := t.Context()
		const notes Queue[BatchNotification[string]] = "notes"
		task, err := Recurring("nul", "@hourly", Queue[string]("words"), "a\x00b", Options{})
		check(t, err)
		callback, err := Callback(notes, "a\x00b", Options{})
		check(t, err)
		_, batchErr := StartBatch(ctx, db, BatchOptions{OnFinish: callback}, nil)
		scheduleErr := db.Transaction(ctx, func(tx record.Tx) error { return task.Schedule(ctx, tx) })
		for _, got := range []error{scheduleErr, batchErr, Scheduler{Static: []Task{task}}.Sync(ctx, db)} {
			if e.name == "postgres" && !errors.Is(got, ErrSerialization) {
				t.Fatalf("got %v, want a serialization error", got)
			}
		}
		if e.name == "sqlite" {
			check(t, errors.Join(scheduleErr, batchErr))
		}
	})
}

func TestZeroScheduler(t *testing.T) {
	t.Parallel()
	if (Scheduler{}).enabled() {
		t.Fatal("a zero scheduler started")
	}
	// Setting any field, including a new one, must enable it.
	kind := reflect.TypeFor[Scheduler]()
	for i := range kind.NumField() {
		if !kind.Field(i).IsExported() {
			continue // Run sets these itself.
		}
		s := reflect.New(kind).Elem()
		f := s.Field(i)
		switch kind := f.Kind(); {
		case kind == reflect.Func:
			f.Set(reflect.MakeFunc(f.Type(), func([]reflect.Value) []reflect.Value { return nil }))
		case kind == reflect.Slice:
			f.Set(reflect.MakeSlice(f.Type(), 0, 0))
		case kind == reflect.Bool:
			f.SetBool(true)
		case kind == reflect.String:
			f.SetString("UTC")
		default:
			f.SetInt(1)
		}
		if !s.Interface().(Scheduler).enabled() {
			t.Errorf("setting %s did not enable the scheduler", kind.Field(i).Name)
		}
	}
}
