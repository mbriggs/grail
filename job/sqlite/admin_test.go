package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestPausedClaims(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	records := sqlite.Wrap(db)
	const q Queue[int] = "labels"
	if err := q.Submit(ctx, records, 1); err != nil {
		t.Fatal(err)
	}
	active, err := takeLease(ctx, db, string(q))
	if err != nil {
		t.Fatal(err)
	}
	if submitErr := q.Submit(ctx, records, 2); submitErr != nil {
		t.Fatal(submitErr)
	}
	offline := errors.New("offline")
	runner := Runner[int]{Queue: q, Attempts: 1}
	if ok, pollErr := runner.Handle(func(context.Context, int64, int) error { return offline }).mustPoll(t, other)(ctx); !ok || !errors.Is(pollErr, offline) {
		t.Fatal(ok, pollErr)
	}
	failures, err := q.Failures(ctx, records, 0, 10)
	if err != nil || len(failures) != 1 {
		t.Fatal(failures, err)
	}
	if s, statsErr := q.Stats(ctx, sqlite.Wrap(other)); statsErr != nil || s.Failed != 1 || s.Claimed != 1 || s.Ready != 0 || s.Paused {
		t.Fatal(s, statsErr)
	}
	if pauseErr := q.Pause(ctx, sqlite.Wrap(other)); pauseErr != nil {
		t.Fatal(pauseErr)
	}
	if ok, retryErr := q.Retry(ctx, sqlite.Wrap(other), failures[0].FailureID); retryErr != nil || !ok {
		t.Fatal(ok, retryErr)
	}
	if submitErr := q.SubmitWith(ctx, records, 3, job.Options{At: time.Now().Add(time.Hour)}); submitErr != nil {
		t.Fatal(submitErr)
	}
	if submitErr := q.Submit(ctx, records, 4); submitErr != nil {
		t.Fatal(submitErr)
	}
	if c, takeErr := takeLease(ctx, db, string(q)); !errors.Is(takeErr, sql.ErrNoRows) {
		t.Fatal("claimed paused work", active, c, takeErr)
	}

	if renewErr := active.renew(ctx, db); renewErr != nil {
		t.Fatal(renewErr)
	}
	if s, statsErr := q.Stats(ctx, sqlite.Wrap(other)); statsErr != nil || s.Failed != 0 || s.Ready != 2 || s.Scheduled != 1 || s.Claimed != 1 || !s.Paused || s.Latency > time.Minute {
		t.Fatal(s, statsErr)
	}
	if finishErr := active.complete(ctx, db); finishErr != nil {
		t.Fatal(finishErr)
	}
	const mail Queue[int] = "mail"
	if submitErr := mail.Submit(ctx, records, 5); submitErr != nil {
		t.Fatal(submitErr)
	}
	if ok, pollErr := mail.Handle(func(context.Context, int64, int) error { return nil }).mustPoll(t, other)(ctx); pollErr != nil || !ok {
		t.Fatal(ok, pollErr)
	}
	if resumeErr := q.Resume(ctx, sqlite.Wrap(other)); resumeErr != nil {
		t.Fatal(resumeErr)
	}
	next, err := takeLease(ctx, db, string(q))
	if err != nil || next.ID != failures[0].JobID || next.Attempt != 1 {
		t.Fatal(next, err)
	}
	if err := q.Pause(ctx, sqlite.Wrap(other)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=1 WHERE id=?", next.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := takeLease(ctx, db, string(q)); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if s, err := q.Stats(ctx, sqlite.Wrap(other)); err != nil || s.Expired != 1 || s.Claimed != 0 || s.Ready != 1 || s.Scheduled != 1 || !s.Paused {
		t.Fatal(s, err)
	}
	if err := q.Resume(ctx, sqlite.Wrap(other)); err != nil {
		t.Fatal(err)
	}
	if c, err := takeLease(ctx, db, string(q)); err != nil || c.ID != next.ID || c.Attempt != 2 {
		t.Fatal(c, err)
	}
}

func TestQueueLatency(t *testing.T) {
	ctx := t.Context()
	db, other := openQueue(t)
	records := sqlite.Wrap(db)
	const q Queue[int] = "print"
	due := time.Now().Add(-5 * time.Minute).Truncate(time.Millisecond)
	if err := q.SubmitWith(ctx, records, 1, job.Options{At: due}); err != nil {
		t.Fatal(err)
	}
	tx, err := other.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Rollback(t, tx)
	if err := q.Pause(ctx, sqlite.Wrap(tx)); err != nil {
		t.Fatal(err)
	}
	if s, err := q.Stats(ctx, records); err != nil || s.Paused || s.Latency < 299*time.Second || s.Latency > time.Since(due)+time.Second || s.Ready != 1 {
		t.Fatal(s, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if s, err := q.Stats(ctx, records); err != nil || !s.Paused || s.Latency < 299*time.Second || s.Ready != 1 {
		t.Fatal(s, err)
	}
	epoch := time.UnixMilli(0)
	if err := q.SubmitWith(ctx, records, 2, job.Options{At: epoch}); err != nil {
		t.Fatal(err)
	}
	if s, err := q.Stats(ctx, records); err != nil || s.Ready != 2 || s.Latency < time.Since(epoch)-time.Minute {
		t.Fatal(s, err)
	}
}
