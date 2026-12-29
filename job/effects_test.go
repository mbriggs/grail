package job

import (
	"context"
	"errors"
	"testing"

	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
)

func TestSettleEffects(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		calls := map[string]int{}
		once := func(key string, result error) error {
			return Once(ctx, db, key, func(context.Context) error { calls[key]++; return result })
		}
		check(t, once("finished", nil))
		for _, key := range []string{"a", "b", "c"} {
			if err := once(key, errors.New("timeout")); !errors.Is(err, ErrOutcomeUnknown) {
				t.Fatal(err)
			}
		}
		var open []jobadmin.Effect
		for after := (jobadmin.Effect{}); ; after = open[len(open)-1] {
			page, err := jobadmin.OpenEffects(ctx, db, after, 1)
			check(t, err)
			if len(page) == 0 {
				break
			}
			open = append(open, page...)
		}
		if len(open) != 3 || open[0].Key != "a" || open[2].Key != "c" || open[0].StartedAt.IsZero() || open[0].JobID != 0 {
			t.Fatalf("%+v", open)
		}
		settled := func(settle func(context.Context, record.DB, jobadmin.Effect) (bool, error), e jobadmin.Effect, want bool) {
			t.Helper()
			if ok, err := settle(ctx, db, e); err != nil || ok != want {
				t.Fatal(ok, err)
			}
		}
		// It took effect after all.
		settled(jobadmin.MarkEffectDone, open[0], true)
		settled(jobadmin.ReleaseEffect, open[0], false)
		check(t, once("a", nil))
		// It didn't. The next call is another attempt, which the old listing can't settle.
		settled(jobadmin.ReleaseEffect, open[1], true)
		if err := once("b", errors.New("timeout")); !errors.Is(err, ErrOutcomeUnknown) {
			t.Fatal(err)
		}
		settled(jobadmin.ReleaseEffect, open[1], false)
		settled(jobadmin.MarkEffectDone, open[1], false)
		if calls["a"] != 1 || calls["b"] != 2 || calls["c"] != 1 {
			t.Fatal(calls)
		}
		if _, err := jobadmin.OpenEffects(ctx, db, jobadmin.Effect{}, 0); err == nil {
			t.Error("accepted an empty page")
		}
		if _, err := jobadmin.ReleaseEffect(ctx, db, jobadmin.Effect{Key: "c"}); err == nil {
			t.Error("released without an attempt")
		}
	})
}

// The failed job goes on once someone has settled its call.
func TestSettledJobRetries(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const q Queue[int] = "mail"
		calls := 0
		handler := q.Handle(func(ctx context.Context, _ int64, _ int) error {
			return Once(ctx, db, "mail:1", func(context.Context) error {
				calls++
				running, err := jobadmin.OpenEffects(ctx, db, jobadmin.Effect{}, 10)
				if err != nil || len(running) != 1 || !running[0].Running || !running[0].Active {
					t.Error(running, err)
					return errors.New("timeout")
				}
				if ok, releaseErr := jobadmin.ReleaseEffect(ctx, db, running[0]); ok || !errors.Is(releaseErr, jobadmin.ErrEffectRunning) {
					t.Error("released a running call", ok, releaseErr)
				}
				return errors.New("timeout")
			})
		})
		check(t, q.Submit(ctx, db, 1))
		if _, err := pollHandler(t, ctx, db, handler); !errors.Is(err, ErrOutcomeUnknown) {
			t.Fatal(err)
		}
		open, err := jobadmin.OpenEffects(ctx, db, jobadmin.Effect{}, 10)
		if err != nil || len(open) != 1 || open[0].Queue != "mail" || open[0].JobID == 0 || open[0].Running || open[0].Active {
			t.Fatal(open, err)
		}
		if ok, finishErr := jobadmin.MarkEffectDone(ctx, db, open[0]); !ok || finishErr != nil {
			t.Fatal(ok, finishErr)
		}
		failed, err := q.Failures(ctx, db, 0, 10)
		if err != nil || len(failed) != 1 {
			t.Fatal(failed, err)
		}
		if n, retryErr := q.Retry(ctx, db, failed[0].ID); n != 1 || retryErr != nil {
			t.Fatal(n, retryErr)
		}
		if worked, err := pollHandler(t, ctx, db, handler); !worked || err != nil || calls != 1 {
			t.Fatal(worked, err, calls)
		}
	})
}

// A job that someone retried can still end the doubt about its call, so it isn't given up.
func TestActiveEffect(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const q Queue[int] = "mail"
		handler := q.Handle(func(ctx context.Context, _ int64, _ int) error {
			return Once(ctx, db, "mail:1", func(context.Context) error { return errors.New("timeout") })
		})
		check(t, q.Submit(ctx, db, 1))
		if _, err := pollHandler(t, ctx, db, handler); !errors.Is(err, ErrOutcomeUnknown) {
			t.Fatal(err)
		}
		failed, err := q.Failures(ctx, db, 0, 1)
		check(t, err)
		if n, retryErr := q.Retry(ctx, db, failed[0].ID); n != 1 || retryErr != nil {
			t.Fatal(n, retryErr)
		}
		open, err := jobadmin.OpenEffects(ctx, db, jobadmin.Effect{}, 10)
		if err != nil || len(open) != 1 || !open[0].Active || open[0].Running {
			t.Fatal(open, err)
		}
	})
}
