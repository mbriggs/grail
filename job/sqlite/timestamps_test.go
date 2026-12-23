package sqlitejob

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

// Match the submission trace in job.TestRailsSubmissionTimes. Force a
// different eligibility time so accidentally reading the lease is visible.
func TestSubmissionTimes(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	records := sqlite.Wrap(db)
	const q Queue[int] = "default"
	const retry Queue[int] = "retries"
	at := time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)
	mustOK(t, q.SubmitWith(ctx, records, 1, job.Options{At: at, Priority: 9, Concurrency: job.Concurrency{Key: "task"}}))
	priority := int32(-2)
	cause := errors.New("resubmit")
	r := Runner[int]{Queue: q, Rules: []Rule[int]{{Name: "busy", Match: func(err error) bool { return errors.Is(err, cause) }, Wait: job.Fixed(time.Hour, 0), Priority: &priority, Queue: retry}}}
	var seen []job.Execution
	handle := func(ctx context.Context, id int64, _ int) error {
		e, ok := job.Current(ctx)
		if !ok || e.JobID != id || e.EnqueuedAt.IsZero() {
			t.Fatal(e)
		}
		seen = append(seen, e)
		return cause
	}
	poll, err := Select(sqlite.Wrap(other), nil, r.Handle(handle), Runner[int]{Queue: retry, Attempts: 1}.Handle(handle))
	mustOK(t, err)
	for range 2 {
		if worked, pollErr := poll(ctx); !worked || !errors.Is(pollErr, cause) {
			t.Fatal(worked, pollErr)
		}
		expire(t, db)
	}
	if len(seen) != 2 {
		t.Fatal(seen)
	}
	first, last := seen[0], seen[1]
	if first.ScheduledAt != at || first.Priority != 9 || first.Queue != "default" || last.JobID != first.JobID || last.Queue != "retries" || last.Priority != -2 || last.EnqueuedAt.Before(first.EnqueuedAt) || last.ScheduledAt.Sub(last.EnqueuedAt) != time.Hour {
		t.Fatal(seen)
	}
	failures, err := retry.Failures(ctx, records, 0, 1)
	if err != nil || len(failures) != 1 || failures[0].ScheduledAt != last.ScheduledAt || failures[0].EnqueuedAt != last.EnqueuedAt {
		t.Fatal(failures, err)
	}
	if ok, err := retry.Retry(ctx, records, failures[0].FailureID); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if worked, err := retry.HandleTx(func(ctx context.Context, _ record.Tx, _ int64, _ int) error {
		e, _ := job.Current(ctx)
		if e.Attempt != 1 || e.ScheduledAt != last.ScheduledAt || e.EnqueuedAt != last.EnqueuedAt {
			t.Fatal(e, last)
		}
		return nil
	}).mustPoll(t, other)(ctx); !worked || err != nil {
		t.Fatal(worked, err)
	}
}

func TestLeaseSubmissionTimes(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	const q Queue[int] = "lease"
	mustOK(t, q.Submit(ctx, sqlite.Wrap(db), 1))
	first, err := takeLease(ctx, db, string(q))
	mustOK(t, err)
	mustOK(t, first.renew(ctx, db))
	mustOK(t, first.release(ctx, db))
	second, err := takeLease(ctx, other, string(q))
	mustOK(t, err)
	expire(t, db)
	third, err := takeLease(ctx, db, string(q))
	mustOK(t, err)
	for _, c := range []lease{first, second, third} {
		if !c.EnqueuedAt.Valid || c.EnqueuedAt != first.EnqueuedAt || c.ScheduledAt != first.EnqueuedAt {
			t.Fatal(c)
		}
	}
}

func TestCallbackSubmissionTimes(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	const q Queue[job.BatchResult] = "summary"
	for _, at := range []time.Time{time.UnixMilli(0), time.Unix(1, 1), time.Time{}} {
		_, err := StartBatch(ctx, sqlite.Wrap(db), BatchOptions{OnFinish: BatchCallback{Queue: q, At: at}}, nil)
		mustOK(t, err)
		worked, err := q.Handle(func(ctx context.Context, _ int64, _ job.BatchResult) error {
			e, _ := job.Current(ctx)
			want := at.UTC()
			if want.IsZero() {
				want = e.EnqueuedAt
			} else if want.Nanosecond()%1_000_000 != 0 {
				want = want.Truncate(time.Millisecond).Add(time.Millisecond)
			}
			if e.EnqueuedAt.IsZero() || e.ScheduledAt != want {
				t.Errorf("requested %v got %+v", at, e)
			}
			return nil
		}).mustPoll(t, other)(ctx)
		if !worked || err != nil {
			t.Fatal(worked, err)
		}
	}
}
