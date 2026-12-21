package job

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestHookContinuation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var retained Next
	var n int
	duplicate := Hook[int](func(ctx context.Context, _ record.Tx, _ *int, next Next) error {
		retained = next
		check(t, next(ctx))
		_ = next(ctx)
		return nil
	})
	if err := duplicate.run(ctx, nil, &n, func(context.Context) error { n++; return nil }); !errors.Is(err, jobrun.ErrNext) || n != 1 {
		t.Fatal(n, err)
	}
	if err := retained(ctx); !errors.Is(err, jobrun.ErrNext) || n != 1 {
		t.Fatal(n, err)
	}
	swallow := Hook[int](func(ctx context.Context, _ record.Tx, _ *int, next Next) error {
		defer func() {
			if v := recover(); v != nil && v != "oops" {
				t.Errorf("unexpected hook panic: %v", v)
			}
		}()
		_ = next(ctx)
		return nil
	})
	cause := errors.New("failed write")
	if err := swallow.run(ctx, nil, &n, func(context.Context) error { return cause }); !errtree.Exact(err, cause) {
		t.Fatal(err)
	}
	if err := swallow.run(ctx, nil, &n, func(context.Context) error { panic("oops") }); !errtree.Exact(err, jobrun.ErrIncomplete) {
		t.Fatal(err)
	}
}

func TestDuplicateCallbackProducer(t *testing.T) {
	p := ForCallbacks(Producer[BatchResult]{Queue: "notify"})
	if poll, err := BatchCallbacks(nil, p, p); poll != nil || err == nil || err.Error() != "job: invalid or duplicate callback producer" {
		t.Fatal("duplicate producer registration", err)
	}
}

func TestProducerLifecycle(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	_, err := db.Exec(ctx, "CREATE TABLE audit (value integer)")
	check(t, err)
	after := errors.New("after enqueue")
	at := time.Now().UTC().Add(time.Hour).Truncate(time.Microsecond)
	var commits []int
	p := Producer[int]{Queue: "submit", AroundEnqueue: func(ctx context.Context, tx record.Tx, e *Entry[int], next Next) error {
		value := e.Value
		check(t, record.AfterCommit(tx, func() { commits = append(commits, value) }))
		_, err := tx.Exec(ctx, "INSERT INTO audit VALUES($1)", value)
		if err != nil || value == 0 {
			return err
		}
		e.Value *= 10
		e.Options.At = at
		e.Options.Priority = -5
		if err := next(ctx); err != nil {
			return err
		}
		e.Options.At = time.Time{}
		if value == 1 {
			return after
		}
		return nil
	}}
	check(t, pg.Wrap(db).Transaction(ctx, func(tx record.Tx) error {
		for i, want := range []error{ErrAborted, after, nil} {
			var err error
			if i == 2 {
				err = p.SubmitWith(ctx, tx, i, Options{At: at})
			} else {
				err = p.Submit(ctx, tx, i)
			}
			if !errors.Is(err, want) {
				t.Fatalf("%d: %v", i, err)
			}
		}
		if len(commits) != 0 {
			t.Fatal(commits)
		}
		return p.Queue.EnqueueAll(ctx, tx, []int{3, 4})
	}))
	if !slices.Equal(commits, []int{2}) {
		t.Fatal(commits)
	}
	checkKinds(t, *events, Enqueue, EnqueueAt, EnqueueAt, EnqueueAll)
	if !(*events)[0].Skipped || (*events)[0].Count != 0 || !errtree.Exact((*events)[1].Err, after) || (*events)[2].ScheduledAt != at || !(*events)[2].InTransaction {
		t.Fatal(*events)
	}
	var values []int
	check(t, db.QueryRow(ctx, "SELECT array_agg(value) FROM audit").Scan(&values))
	if !slices.Equal(values, []int{2}) {
		t.Fatal(values)
	}
	check(t, db.QueryRow(ctx, "SELECT array_agg(payload::int ORDER BY id) FROM grail_jobs.pending").Scan(&values))
	if !slices.Equal(values, []int{20, 3, 4}) {
		t.Fatal(values)
	}
	var ok bool
	check(t, db.QueryRow(ctx, "SELECT priority=-5 AND available_at=$1 FROM grail_jobs.pending WHERE payload='20'::jsonb", at).Scan(&ok))
	if !ok {
		t.Fatal("options not applied")
	}
}

func TestTransactionalPerformHook(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	_, err := db.Exec(ctx, "CREATE TABLE audit (value integer)")
	check(t, err)
	const q Queue[int] = "work"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueAll(ctx, pg.WrapTx(tx), []int{1, 2}) }))
	after := errors.New("after perform")
	type key struct{}
	var calls []int
	r := Runner[int]{Queue: q, Rules: []Rule[int]{{Match: func(err error) bool { return errors.Is(err, after) }, Name: "temporary", Attempts: 2, Wait: Fixed(0, 0)}},
		AroundPerform: func(ctx context.Context, tx record.Tx, v *int, next Next) error {
			exec, ok := Current(ctx)
			if !ok || tx == nil {
				t.Fatal(exec)
			}
			_, execErr := tx.Exec(ctx, "INSERT INTO audit VALUES($1)", *v)
			if *v == 1 || execErr != nil {
				return execErr
			}
			*v += 10
			if nextErr := next(context.WithValue(ctx, key{}, exec.JobID)); nextErr != nil {
				return nextErr
			}
			if exec.Attempt == 1 {
				return after
			}
			return nil
		}}
	poll, err := Select(pg.Wrap(db), []string{"work"}, r.HandleTx(func(ctx context.Context, tx record.Tx, id int64, v int) error {
		if ctx.Value(key{}) != id {
			t.Fatal(id)
		}
		calls = append(calls, v)
		_, execErr := tx.Exec(ctx, "INSERT INTO audit VALUES($1)", v)
		return execErr
	}))
	check(t, err)
	for _, want := range []error{nil, after, nil} {
		worked, err := poll(ctx)
		if !worked || !errors.Is(err, want) {
			t.Fatal(worked, err)
		}
	}
	checkKinds(t, *events, EnqueueAll, Claim, Started, Discarded, Claim, Started, RetryScheduled, Claim, Started, Completed)
	if !errtree.Exact((*events)[3].Cause, ErrAborted) || !slices.Equal(calls, []int{12, 12}) {
		t.Fatal(*events, calls)
	}
	var values []int
	check(t, db.QueryRow(ctx, "SELECT array_agg(value ORDER BY value) FROM audit").Scan(&values))
	if !slices.Equal(values, []int{2, 12}) {
		t.Fatal(values)
	}
}

func TestExternalPerformHook(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "external"
	check(t, q.Submit(ctx, pg.Wrap(db), 1))
	r := Runner[int]{Queue: q, AroundPerform: func(ctx context.Context, tx record.Tx, v *int, next Next) error {
		if tx != nil {
			t.Fatal("external hook has transaction")
		}
		exec, _ := Current(ctx)
		if exec.Attempt == 1 {
			panic("before perform")
		}
		return next(ctx)
	}}
	calls := 0
	handle := func(context.Context, int64, int) error { calls++; return nil }
	if _, err := pollOne(ctx, db, r.Handle(handle)); err == nil {
		t.Fatal("panic lost")
	}
	_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
	check(t, err)
	_, err = pollOne(ctx, db, r.Handle(handle))
	check(t, err)
	if calls != 1 {
		t.Fatal(calls)
	}
	checkKinds(t, *events, Enqueue, Claim, Started, RetryScheduled, Claim, Started, Completed)
}

func TestProducerPanics(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	p := Producer[int]{Queue: "submit", AroundEnqueue: func(ctx context.Context, tx record.Tx, e *Entry[int], next Next) error {
		if err := next(ctx); err != nil {
			return err
		}
		if e.Value == 1 {
			panic("before commit")
		}
		return record.AfterCommit(tx, func() { panic("after commit") })
	}}
	for i, want := range []string{"before commit", "after commit"} {
		func() {
			defer func() {
				if v := recover(); v != want {
					t.Fatal(v)
				}
			}()
			_ = p.Submit(ctx, pg.Wrap(db), i+1)
		}()
	}
	checkKinds(t, *events, Enqueue, Enqueue)
	if (*events)[0].Err == nil || (*events)[1].Err != nil {
		t.Fatal(*events)
	}
	var values []int
	check(t, db.QueryRow(ctx, "SELECT array_agg(payload::int) FROM grail_jobs.pending").Scan(&values))
	if !slices.Equal(values, []int{2}) {
		t.Fatal(values)
	}
}

func TestNestedEnqueueAbortFollowsParentPolicy(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	parent := Producer[int]{Queue: "parent"}
	check(t, parent.Submit(ctx, pg.Wrap(db), 1))
	child := Producer[int]{Queue: "child", AroundEnqueue: func(context.Context, record.Tx, *Entry[int], Next) error {
		return nil
	}}
	runner := Runner[int]{Queue: parent.Queue, AroundPerform: func(ctx context.Context, _ record.Tx, _ *int, next Next) error {
		return next(ctx)
	}, Rules: []Rule[int]{{Name: "child", Match: func(err error) bool { return errors.Is(err, ErrAborted) }}}}
	worked, err := pollOne(ctx, db, runner.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, v int) error {
		return child.Submit(ctx, tx, v)
	}))
	if !worked || !errors.Is(err, ErrAborted) {
		t.Fatal(worked, err)
	}
	checkKinds(t, *events, Enqueue, Claim, Started, Enqueue, RetryScheduled)
	if !(*events)[3].Skipped || (*events)[4].Rule != "child" {
		t.Fatal(*events)
	}
}
