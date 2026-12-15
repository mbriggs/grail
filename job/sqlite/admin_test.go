package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	engine "github.com/mbriggs/grail/internal/sqlitejob"
)

func TestPausedClaims(t *testing.T) {
	ctx := t.Context()
	db, other := openQueue(t)
	const q Queue[int] = "labels"
	if err := q.Enqueue(ctx, db, 1); err != nil {
		t.Fatal(err)
	}
	active, err := engine.Take(ctx, db, string(q))
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Enqueue(ctx, db, 2); err != nil {
		t.Fatal(err)
	}
	offline := errors.New("offline")
	runner := Runner[int]{Queue: q, Attempts: 1}
	if ok, err := runner.Poll(other, func(context.Context, int64, int) error { return offline })(ctx); !ok || !errors.Is(err, offline) {
		t.Fatal(ok, err)
	}
	failures, err := q.Failures(ctx, db, 0, 10)
	if err != nil || len(failures) != 1 {
		t.Fatal(failures, err)
	}
	if s, err := q.Stats(ctx, other); err != nil || s.Failed != 1 || s.Claimed != 1 || s.Ready != 0 || s.Paused {
		t.Fatal(s, err)
	}
	if err := q.Pause(ctx, other); err != nil {
		t.Fatal(err)
	}
	if ok, err := q.Retry(ctx, other, failures[0].FailureID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := q.EnqueueAt(ctx, db, 3, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := q.Enqueue(ctx, db, 4); err != nil {
		t.Fatal(err)
	}
	if c, err := engine.Take(ctx, db, string(q)); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("claimed paused work", active, c, err)
	}

	if err := active.Renew(ctx, db); err != nil {
		t.Fatal(err)
	}
	if s, err := q.Stats(ctx, other); err != nil || s.Failed != 0 || s.Ready != 2 || s.Scheduled != 1 || s.Claimed != 1 || !s.Paused || s.Latency > time.Minute {
		t.Fatal(s, err)
	}
	if err := active.Finish(ctx, db); err != nil {
		t.Fatal(err)
	}
	const mail Queue[int] = "mail"
	if err := mail.Enqueue(ctx, db, 5); err != nil {
		t.Fatal(err)
	}
	if ok, err := mail.Poll(other, func(context.Context, int64, int) error { return nil })(ctx); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := q.Resume(ctx, other); err != nil {
		t.Fatal(err)
	}
	next, err := engine.Take(ctx, db, string(q))
	if err != nil || next.ID != failures[0].JobID || next.Attempt != 1 {
		t.Fatal(next, err)
	}
	if err := q.Pause(ctx, other); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=1 WHERE id=?", next.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Take(ctx, db, string(q)); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if s, err := q.Stats(ctx, other); err != nil || s.Expired != 1 || s.Claimed != 0 || s.Ready != 1 || s.Scheduled != 1 || !s.Paused {
		t.Fatal(s, err)
	}
	if err := q.Resume(ctx, other); err != nil {
		t.Fatal(err)
	}
	if c, err := engine.Take(ctx, db, string(q)); err != nil || c.ID != next.ID || c.Attempt != 2 {
		t.Fatal(c, err)
	}
}

func TestQueueLatency(t *testing.T) {
	ctx := t.Context()
	db, other := openQueue(t)
	const q Queue[int] = "print"
	due := time.Now().Add(-5 * time.Minute).Truncate(time.Millisecond)
	if err := q.EnqueueAt(ctx, db, 1, due); err != nil {
		t.Fatal(err)
	}
	tx, err := other.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := q.Pause(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if s, err := q.Stats(ctx, db); err != nil || s.Paused || s.Latency < 299*time.Second || s.Latency > time.Since(due)+time.Second || s.Ready != 1 {
		t.Fatal(s, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if s, err := q.Stats(ctx, db); err != nil || !s.Paused || s.Latency < 299*time.Second || s.Ready != 1 {
		t.Fatal(s, err)
	}
}
