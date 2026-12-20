//go:build !grail_sqlite

package job

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testdb"
)

func TestContinuationObserver(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var buf bytes.Buffer
	logger := LogEvents(slog.New(slog.NewJSONHandler(&buf, nil)))
	var events []Event
	ctx = WithObserver(ctx, func(ctx context.Context, e Event) {
		events = append(events, e)
		logger(ctx, e)
		if err := Pause(ctx); !errors.Is(err, ErrInvalidStep) {
			t.Fatal("observer could pause handler", err)
		}
		if e.Kind == StepStarted {
			e.Continuation.Step = "mutated"
			panic("observer failure")
		}
	})
	c, err := loadContinuation([]byte(`{"completed":["prepare"],"current":"publish","cursor":"private cursor"}`))
	check(t, err)
	ctx = context.WithValue(ctx, continuationKey{}, c)
	check(t, (Step{Name: "prepare"}).Run(ctx, func() error { t.Fatal("skipped step ran"); return nil }))
	failure := errors.New("private error")
	err = RunCursor(ctx, Step{Name: "publish"}, "", func(cur *Cursor[string]) error {
		if cur.Value() != "private cursor" {
			t.Fatal(cur.Value())
		}
		return failure
	})
	if !errtree.Exact(err, failure) {
		t.Fatal(err)
	}
	checkKinds(t, events, StepSkipped, StepStarted, StepFinished)
	end := events[2]
	if !errtree.Exact(end.Cause, failure) || !end.Continuation.Resumed || end.Continuation.Step != "publish" || end.Continuation.LastCompleted != "prepare" || end.Continuation.CompletedSteps != 1 || end.Duration <= 0 {
		t.Fatal(end)
	}
	if strings.Contains(buf.String(), "private") {
		t.Fatal(buf.String())
	}
	for _, field := range []string{`"level":"ERROR"`, `"step_resumed":true`, `"step":"publish"`, `"completed_steps":1`, `"last_completed_step":"prepare"`} {
		if !strings.Contains(buf.String(), field) {
			t.Fatal(field, buf.String())
		}
	}
}

func TestContinuationPanicAndPause(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "phases"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueAll(ctx, tx, []int{1, 2}) }))
	r := Runner[int]{Queue: q, Resume: &ResumePolicy[int]{Wait: Fixed(0, 0)}}
	handle := func(ctx context.Context, _ int64, v int) error {
		return (Step{Name: "work"}).Run(ctx, func() error {
			if v == 1 {
				panic("private failure")
			}
			return Pause(ctx)
		})
	}
	_, err := r.PerformOne(ctx, db, handle)
	if err == nil || !strings.Contains(err.Error(), "private failure") {
		t.Fatal(err)
	}
	checkKinds(t, *events, EnqueueAll, Claim, Started, StepStarted, StepFinished, RetryScheduled)
	end := (*events)[4]
	if end.Cause == nil || strings.Contains(end.Cause.Error(), "private") || end.Continuation.Reason != "" {
		t.Fatal(end)
	}
	*events = nil
	_, err = r.PerformOne(ctx, db, handle)
	check(t, err)
	checkKinds(t, *events, Claim, Started, StepStarted, ContinuationInterrupted, StepFinished, ResumeScheduled)
	end = (*events)[4]
	if end.Cause != nil || end.Continuation.Reason != PauseRequested || end.Continuation.CompletedSteps != 0 {
		t.Fatal(end)
	}
}
