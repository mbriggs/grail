package sqlitejob

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
)

func TestNamedRetryBudgets(t *testing.T) {
	t.Parallel()
	db, other := openQueue(t)
	var events []report.Event
	ctx := report.WithSubscriber(t.Context(), "test", func(_ context.Context, e report.Event) { events = append(events, e) })
	const q Queue[string] = "uploads"
	const slow Queue[string] = "slow"
	timeout, offline, quota := errors.New("timeout"), errors.New("offline"), errors.New("quota")
	var delays []int
	priority := int32(-2)
	rules := []Rule[string]{
		{Name: "network", Attempts: 3, Match: func(err error) bool { return errors.Is(err, timeout) || errors.Is(err, offline) }, Wait: func(n int, _ error) time.Duration { delays = append(delays, n); return 0 }, Queue: slow, Priority: &priority, Report: true},
		{Name: "quota", Attempts: job.Unlimited, Match: func(err error) bool { return errors.Is(err, quota) }, Wait: job.Fixed(0, 0)},
	}
	mustOK(t, q.Submit(ctx, sqlite.Wrap(db), "document"))
	var id int64
	run := func(cause error) {
		t.Helper()
		handle := func(_ context.Context, key int64, value string) error {
			if id == 0 {
				id = key
			}
			if key != id || value != "document" {
				t.Fatal(key, value)
			}
			return fmt.Errorf("upload: %w", cause)
		}
		// Rebuild the consumer each time so counters must survive on disk.
		poll, err := Select(sqlite.Wrap(other), nil, Runner[string]{Queue: q, Rules: rules}.Handle(handle), Runner[string]{Queue: slow, Rules: rules}.Handle(handle))
		mustOK(t, err)
		worked, err := poll(ctx)
		if !worked || !errors.Is(err, cause) {
			t.Fatal(worked, err)
		}
		db, other = other, db
	}
	run(timeout)
	checkCounts(t, db, q, job.Stats{})
	for range 7 {
		run(quota)
	}
	run(offline)
	run(timeout)
	if !slices.Equal(delays, []int{1, 2}) {
		t.Fatal(delays)
	}
	if len(events) != 3 || !events[0].Handled || !events[1].Handled || events[2].Handled || events[2].Fields["queue"] != "slow" {
		t.Fatal(events)
	}
	failures, err := slow.Failures(ctx, sqlite.Wrap(db), 0, 10)
	mustOK(t, err)
	if len(failures) != 1 || failures[0].Attempts != 10 || failures[0].JobID != id || failures[0].Priority != -2 {
		t.Fatal(failures)
	}
	ok, err := slow.Retry(ctx, sqlite.Wrap(db), failures[0].FailureID)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	run(offline)
	if !slices.Equal(delays, []int{1, 2, 1}) {
		t.Fatal(delays)
	}
}

func TestStopRollbackAndFencing(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	_, err := db.ExecContext(ctx, "CREATE TABLE effects(step TEXT)")
	mustOK(t, err)
	const q Queue[int] = "labels"
	opts := job.Options{Concurrency: job.Concurrency{Key: "printer"}}
	for i := 1; i <= 3; i++ {
		mustOK(t, q.SubmitWith(ctx, sqlite.Wrap(db), i, opts))
	}
	failure := errors.New("offline")
	var callbacks []string
	rule := Rule[int]{Name: "printer", Attempts: 1, Match: func(e error) bool { return errors.Is(e, failure) },
		Handle: func(ctx context.Context, tx record.Tx, v *int, s job.Stop) error {
			if v == nil || int64(*v) != s.JobID || !s.Discarded || s.Rule != "printer" || s.Attempts != 1 || !errors.Is(s.Cause, failure) {
				t.Fatal(v, s)
			}
			callbacks = append(callbacks, "handle")
			_, execErr := tx.Exec(ctx, "INSERT INTO effects VALUES ('handle')")
			return execErr
		}}
	r := Runner[int]{Queue: q, Rules: []Rule[int]{rule}, OnStop: func(ctx context.Context, tx record.Tx, s job.Stop) error {
		callbacks = append(callbacks, "stop")
		_, execErr := tx.Exec(ctx, "INSERT INTO effects VALUES ('stop')")
		if execErr != nil {
			return execErr
		}
		if s.JobID == 2 {
			panic("stop failed")
		}
		return nil
	}}
	poll := r.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, _ int) error {
		_, execErr := tx.Exec(ctx, "INSERT INTO effects VALUES ('handler')")
		if execErr != nil {
			return execErr
		}
		return failure
	}).mustPoll(t, db)
	if worked, pollErr := poll(ctx); !worked || pollErr != nil {
		t.Fatal(worked, pollErr)
	}
	checkCounts(t, other, q, job.Stats{Ready: 1, Blocked: 1})
	if worked, pollErr := poll(ctx); !worked || !errors.Is(pollErr, failure) || !strings.Contains(pollErr.Error(), "stop failed") {
		t.Fatal(worked, pollErr)
	}
	checkCounts(t, other, q, job.Stats{Ready: 1, Failed: 1})
	var steps string
	mustOK(t, other.QueryRowContext(ctx, "SELECT group_concat(step,',' ORDER BY rowid) FROM effects").Scan(&steps))
	if steps != "handle,stop" {
		t.Fatal(steps)
	}
	var next lease
	worked, err := r.Handle(func(ctx context.Context, id int64, v int) error {
		_, execErr := other.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=0 WHERE id=?", id)
		mustOK(t, execErr)
		var claimErr error
		next, claimErr = takeLease(ctx, other, string(q))
		mustOK(t, claimErr)
		return failure
	}).mustPoll(t, db)(ctx)
	if !worked || !errors.Is(err, job.ErrClaimLost) || !slices.Equal(callbacks, []string{"handle", "stop", "handle", "stop"}) {
		t.Fatal(worked, err, callbacks)
	}
	mustOK(t, next.complete(ctx, other))
}

func TestRuleBoundaries(t *testing.T) {
	t.Parallel()
	db, other := openQueue(t)
	ctx := t.Context()
	const q Queue[int] = "labels"
	match := func(error) bool { return true }
	for _, rule := range []Rule[int]{{Name: "missing"}, {Match: match}, {Match: match, Discard: true, Queue: q}} {
		Runner[int]{Queue: q, Rules: []Rule[int]{rule}}.Handle(func(context.Context, int64, int) error { return nil }).checkInvalid(t, db)
	}
	mustOK(t, Queue[string](q).Submit(ctx, sqlite.Wrap(db), "invalid"))
	var stopped bool
	rule := Rule[int]{Discard: true, Match: func(e error) bool { return errors.Is(e, job.ErrInvalidPayload) }, Handle: func(_ context.Context, _ record.Tx, v *int, s job.Stop) error {
		stopped = true
		if v != nil || !s.Discarded {
			t.Fatal(v, s)
		}
		return nil
	}}
	reject := func(context.Context, int64, int) error { t.Fatal("unexpected invocation"); return nil }
	if ok, err := (Runner[int]{Queue: q, Rules: []Rule[int]{rule}}).Handle(reject).mustPoll(t, db)(ctx); !ok || err != nil || !stopped {
		t.Fatal(ok, err, stopped)
	}
	mustOK(t, q.Submit(ctx, sqlite.Wrap(db), 10))
	for range 2 {
		c, err := takeLease(ctx, other, string(q))
		mustOK(t, err)
		_, err = db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=0 WHERE id=?", c.ID)
		mustOK(t, err)
	}
	r := Runner[int]{Queue: q, Attempts: 2, Rules: []Rule[int]{{Name: "always", Match: match, Attempts: job.Unlimited}}}
	if ok, err := r.Handle(reject).mustPoll(t, db)(ctx); !ok || err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatal(ok, err)
	}
	checkCounts(t, db, q, job.Stats{Failed: 1})
}
