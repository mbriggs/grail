package sqlitejob

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestIndividualHooks(t *testing.T) {
	t.Parallel()
	const want = "enqueue 0\nenqueue 1\nqueued 10\nenqueue 2\nqueued 20\nperform 10\nperform 20\nprint 21\ndone 21\n"
	if got := individualHooks(t); got != want {
		t.Fatalf("individual hooks %q, want %q", got, want)
	}
}

func individualHooks(t *testing.T) string {
	t.Helper()
	db, other := openQueue(t)
	ctx := t.Context()
	var trace strings.Builder
	p := Producer[int]{Queue: "labels", AroundEnqueue: func(ctx context.Context, tx record.Tx, e *job.Entry[int], next job.Next) error {
		fmt.Fprintln(&trace, "enqueue", e.Value)
		if e.Value == 0 {
			return nil
		}
		e.Value *= 10
		if err := next(ctx); err != nil {
			return err
		}
		fmt.Fprintln(&trace, "queued", e.Value)
		return nil
	}}
	for i := range 3 {
		err := p.Submit(ctx, sqlite.Wrap(db), i)
		if i == 0 && errtree.Exact(err, job.ErrAborted) {
			continue
		}
		mustOK(t, err)
	}
	r := Runner[int]{Queue: p.Queue, AroundPerform: func(ctx context.Context, tx record.Tx, v *int, next job.Next) error {
		if tx != nil {
			t.Fatal("unexpected writer")
		}
		fmt.Fprintln(&trace, "perform", *v)
		if *v == 10 {
			return nil
		}
		*v++
		if err := next(ctx); err != nil {
			return err
		}
		fmt.Fprintln(&trace, "done", *v)
		return nil
	}}
	poll := r.Handle(func(_ context.Context, _ int64, v int) error { fmt.Fprintln(&trace, "print", v); return nil }).mustPoll(t, other)
	for i := range 3 {
		if ok, err := poll(ctx); ok != (i < 2) || err != nil {
			t.Fatal(i, ok, err)
		}
	}
	return trace.String()
}

func TestRailsIndividualHooks(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	got := individualHooks(t)
	cmd := testcases.Ruby(t.Context(), "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "activemodel/lib"), "-I"+filepath.Join(root, "activejob/lib"), "../testdata/individual_hooks.rb")
	data, err := cmd.CombinedOutput()
	if err != nil || string(data) != got {
		t.Fatalf("Rails %s\nSQLite %s\n%v", data, got, err)
	}
}

func TestProducerLifecycle(t *testing.T) {
	t.Parallel()
	db, other := openQueue(t)
	var events []job.Event
	ctx := job.WithObserver(t.Context(), func(_ context.Context, e job.Event) { events = append(events, e) })
	_, err := db.ExecContext(t.Context(), "CREATE TABLE audit(value INTEGER)")
	mustOK(t, err)
	after := errors.New("after enqueue")
	at := time.Now().Add(time.Hour)
	var committed []int
	p := Producer[int]{Queue: "labels", AroundEnqueue: func(ctx context.Context, tx record.Tx, e *job.Entry[int], next job.Next) error {
		v := e.Value
		_, execErr := tx.Exec(ctx, "INSERT INTO audit VALUES (?)", v)
		if execErr != nil {
			return execErr
		}
		if afterCommitErr := record.AfterCommit(tx, func() { committed = append(committed, v) }); afterCommitErr != nil {
			return afterCommitErr
		}
		if v == 0 {
			return nil
		}
		e.Value *= 10
		e.Options.Priority = -5
		if nextErr := next(ctx); nextErr != nil {
			return nextErr
		}
		e.Options = job.Options{}
		if v == 1 {
			return after
		}
		return nil
	}}
	_, err = sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
		for i, want := range []error{job.ErrAborted, after, nil} {
			if got := p.SubmitWith(ctx, tx, i, job.Options{At: at}); !errtree.Exact(got, want) {
				t.Fatalf("%d: %v", i, got)
			}
		}
		if len(committed) != 0 {
			t.Fatal(committed)
		}
		return 0, p.Queue.EnqueueAll(ctx, tx, []int{3})
	})
	mustOK(t, err)
	var audit string
	mustOK(t, other.QueryRowContext(t.Context(), "SELECT group_concat(value) FROM audit").Scan(&audit))
	if audit != "2" || !slices.Equal(committed, []int{2}) {
		t.Fatal(audit, committed)
	}
	if len(events) != 4 || !events[0].Skipped || events[0].Count != 0 || events[0].Err != nil || !errtree.Exact(events[1].Err, after) || !events[2].InTransaction || events[2].Priority != -5 || events[2].ScheduledAt != at || events[3].Kind != job.EnqueueAll {
		t.Fatal(events)
	}
	var printed []int
	poll := p.Queue.Handle(func(_ context.Context, _ int64, v int) error { printed = append(printed, v); return nil }).mustPoll(t, other)
	for i, want := range []bool{true, false, true, false} {
		if i == 2 {
			expire(t, db)
		}
		if got, err := poll(ctx); got != want || err != nil {
			t.Fatal(i, got, err)
		}
	}
	if !slices.Equal(printed, []int{3, 20}) {
		t.Fatal(printed)
	}
}

func TestTransactionalPerformHook(t *testing.T) {
	t.Parallel()
	db, other := openQueue(t)
	var outcomes []job.EventKind
	ctx := job.WithObserver(t.Context(), func(_ context.Context, e job.Event) {
		if e.Kind == job.Discarded || e.Kind == job.RetryScheduled || e.Kind == job.Completed {
			outcomes = append(outcomes, e.Kind)
		}
	})
	_, err := db.ExecContext(t.Context(), "CREATE TABLE audit(value INTEGER)")
	mustOK(t, err)
	after := errors.New("printer busy")
	var stops []job.Stop
	r := Runner[int]{Queue: "print", Rules: []Rule[int]{{Name: "busy", Attempts: 2, Wait: job.Fixed(0, 0), Match: func(err error) bool { return errors.Is(err, after) }}},
		OnStop: func(_ context.Context, _ record.Tx, s job.Stop) error { stops = append(stops, s); return nil },
		AroundPerform: func(ctx context.Context, tx record.Tx, v *int, next job.Next) error {
			if _, err := tx.Exec(ctx, "INSERT INTO audit VALUES (?)", *v); err != nil {
				return err
			}
			if *v == 1 {
				return nil
			}
			*v += 10
			if err := next(ctx); err != nil {
				return err
			}
			if e, _ := job.Current(ctx); e.Attempt == 1 {
				return after
			}
			return nil
		}}
	for _, v := range []int{1, 2} {
		mustOK(t, r.Queue.Submit(ctx, sqlite.Wrap(db), v))
	}
	poll := r.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, v int) error {
		_, err := tx.Exec(ctx, "INSERT INTO audit VALUES (?)", v)
		return err
	}).mustPoll(t, other)
	for i, want := range []error{nil, after, nil} {
		if ok, err := poll(ctx); !ok || !errors.Is(err, want) {
			t.Fatal(i, ok, err)
		}
		var got string
		mustOK(t, db.QueryRowContext(t.Context(), "SELECT coalesce(group_concat(value),'') FROM audit").Scan(&got))
		if i < 2 && got != "" || i == 2 && got != "2,12" {
			t.Fatal(i, got)
		}
	}
	if len(stops) != 1 || !errtree.Exact(stops[0].Cause, job.ErrAborted) || !stops[0].Discarded || !slices.Equal(outcomes, []job.EventKind{job.Discarded, job.RetryScheduled, job.Completed}) {
		t.Fatal(stops, outcomes)
	}
	checkCounts(t, db, r.Queue, job.Stats{})
}

func TestProducerPanics(t *testing.T) {
	t.Parallel()
	db, _ := openQueue(t)
	var events []job.Event
	ctx := job.WithObserver(t.Context(), func(_ context.Context, e job.Event) { events = append(events, e) })
	p := Producer[int]{Queue: "print", AroundEnqueue: func(ctx context.Context, tx record.Tx, e *job.Entry[int], next job.Next) error {
		if err := next(ctx); err != nil {
			return err
		}
		if e.Value == 0 {
			panic("hook")
		}
		return record.AfterCommit(tx, func() { panic("commit") })
	}}
	for i, want := range []string{"hook", "commit"} {
		func() {
			defer func() {
				if got := recover(); got != want {
					t.Fatalf("panic %v want %s", got, want)
				}
			}()
			_ = p.Submit(ctx, sqlite.Wrap(db), i)
		}()
		checkCounts(t, db, p.Queue, job.Stats{Ready: int64(i)})
	}
	if len(events) != 2 || events[0].Err == nil || events[1].Err != nil {
		t.Fatal(events)
	}
}

func TestNestedEnqueueAbort(t *testing.T) {
	t.Parallel()
	db, _ := openQueue(t)
	ctx := t.Context()
	child := Producer[int]{Queue: "child", AroundEnqueue: func(context.Context, record.Tx, *job.Entry[int], job.Next) error { return nil }}
	parent := Runner[int]{Queue: "parent", Rules: []Rule[int]{{Name: "child", Match: func(err error) bool { return errors.Is(err, job.ErrAborted) }, Attempts: 2, Wait: job.Fixed(0, 0)}}}
	mustOK(t, parent.Queue.Submit(ctx, sqlite.Wrap(db), 1))
	poll := parent.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, v int) error {
		if e, _ := job.Current(ctx); e.Attempt == 1 {
			return child.Submit(ctx, tx, v)
		}
		return child.Queue.Enqueue(ctx, tx, v)
	}).mustPoll(t, db)
	for i, want := range []error{job.ErrAborted, nil} {
		if ok, err := poll(ctx); !ok || !errors.Is(err, want) {
			t.Fatal(i, ok, err)
		}
	}
	checkCounts(t, db, child.Queue, job.Stats{Ready: 1})
}

func TestPerformHookPause(t *testing.T) {
	t.Parallel()
	db, _ := openQueue(t)
	ctx := t.Context()
	var finished int
	r := Runner[int]{Queue: "pages", Resume: &ResumePolicy[int]{Wait: job.Fixed(0, 0)}, AroundPerform: func(ctx context.Context, tx record.Tx, _ *int, next job.Next) error {
		if !errors.Is(job.Pause(ctx), job.ErrInvalidStep) {
			t.Fatal("hook owns continuation")
		}
		if err := next(ctx); err != nil {
			return err
		}
		finished++
		return nil
	}}
	mustOK(t, r.Queue.Submit(ctx, sqlite.Wrap(db), 1))
	var pages []int
	poll := r.Handle(func(ctx context.Context, _ int64, v int) error {
		return job.RunCursor(ctx, job.Step{Name: "page"}, 0, func(c *job.Cursor[int]) error {
			pages = append(pages, c.Value())
			if c.Value() == 0 {
				return c.Pause(v)
			}
			return nil
		})
	}).mustPoll(t, db)
	for range 2 {
		if ok, err := poll(ctx); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	if finished != 2 || !slices.Equal(pages, []int{0, 1}) {
		t.Fatal(finished, pages)
	}
	checkCounts(t, db, r.Queue, job.Stats{})
}
