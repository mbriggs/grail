package job

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testcases/pgproxy"
	pgtest "github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func eachPoll(t *testing.T, run func(t *testing.T, build func(record.DB, Handler) Poll)) {
	for name, build := range map[string]func(record.DB, Handler) (Poll, error){
		"single":  func(db record.DB, h Handler) (Poll, error) { return h.Poll(db) },
		"several": func(db record.DB, h Handler) (Poll, error) { return Select(db, nil, h) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run(t, func(db record.DB, h Handler) Poll {
				poll, err := build(db, h)
				check(t, err)
				return poll
			})
		})
	}
}

const deferredChildren = "CREATE TABLE parents(id int PRIMARY KEY); CREATE TABLE children(parent_id int REFERENCES parents DEFERRABLE INITIALLY DEFERRED)"

func insertOrphan(ctx context.Context, tx record.Tx) error {
	_, err := tx.Exec(ctx, "INSERT INTO children VALUES (1)")
	return err
}

// A deferred constraint only fails at the commit. Rules and OnStop must still hear of it.
func TestDeferredConstraintUsesAttempts(t *testing.T) {
	t.Parallel()
	eachPoll(t, func(t *testing.T, build func(record.DB, Handler) Poll) {
		const lane Queue[int] = "lane"
		raw := pgtest.Postgres(t, Migrations())
		db, ctx := pg.Wrap(raw), t.Context()
		_, err := raw.Exec(ctx, deferredChildren)
		check(t, err)
		enqueueOne(t, db, lane, 7)
		runs, stops := 0, 0
		poll := build(db, Runner[int]{Queue: lane, Attempts: 2, OnStop: func(_ context.Context, _ record.Tx, value *int, stop Stop) error {
			if stops++; *value != 7 || !strings.Contains(stop.Cause.Error(), "23503") {
				t.Errorf("stopped %d with %v", *value, stop.Cause)
			}
			return nil
		}}.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, _ int) error {
			runs++
			return insertOrphan(ctx, tx)
		}))
		for i := range 4 {
			if _, pollErr := poll(ctx); (pollErr != nil) != (i < 2) {
				t.Errorf("poll %d: %v", i, pollErr)
			}
			_, err = raw.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now() WHERE failed_at IS NULL")
			check(t, err)
		}
		stats, err := lane.Stats(ctx, db)
		check(t, err)
		if runs != 2 || stops != 1 || stats != (Stats{Failed: 1}) {
			t.Fatalf("ran %d times, stopped %d times, %+v", runs, stops, stats)
		}
	})
}

// An OnStop that breaks one would otherwise never let its job end.
func TestDeferredConstraintInOnStop(t *testing.T) {
	t.Parallel()
	raw := pgtest.Postgres(t, Migrations())
	db, ctx := pg.Wrap(raw), t.Context()
	_, err := raw.Exec(ctx, deferredChildren)
	check(t, err)
	failure := errors.New("no")
	for _, q := range []Queue[int]{"handle", "handletx"} {
		enqueueOne(t, db, q, 1)
		r := Runner[int]{Queue: q, Attempts: 1, OnStop: func(ctx context.Context, tx record.Tx, _ *int, _ Stop) error { return insertOrphan(ctx, tx) }}
		h := r.Handle(func(context.Context, int64, int) error { return failure })
		if q == "handletx" {
			h = r.HandleTx(func(context.Context, record.Tx, int64, int) error { return failure })
		}
		if _, err := pollRecord(ctx, db, h); !errors.Is(err, failure) || !strings.Contains(err.Error(), "23503") {
			t.Errorf("%s: %v", q, err)
		}
		stats, err := q.Stats(ctx, db)
		check(t, err)
		if stats != (Stats{Failed: 1}) {
			t.Errorf("%s: %+v", q, stats)
		}
	}
}

// A job that takes its connection down each time must use up its attempts, and let others run.
func TestLostTransactionUsesAttempts(t *testing.T) {
	t.Parallel()
	eachPoll(t, func(t *testing.T, build func(record.DB, Handler) Poll) {
		const lane Queue[int] = "lane"
		raw := pgtest.Postgres(t, Migrations())
		db, ctx := pg.Wrap(raw), t.Context()
		enqueueOne(t, db, lane, 1)
		enqueueOne(t, db, lane, 2)
		var ran []int
		stops := 0
		poll := build(db, Runner[int]{Queue: lane, Attempts: 2, OnStop: func(context.Context, record.Tx, *int, Stop) error { stops++; return nil }}.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, n int) error {
			if ran = append(ran, n); n == 1 {
				_, err := tx.Exec(ctx, "SELECT pg_terminate_backend(pg_backend_pid())")
				return err
			}
			return nil
		}))
		for range 5 {
			_, _ = poll(ctx)
			var waits bool
			check(t, raw.QueryRow(ctx, "SELECT available_at>clock_timestamp() AND claim_token IS NULL FROM grail_jobs.pending ORDER BY id").Scan(&waits))
			if !waits {
				t.Error("the job is claimed or ready at once")
			}
			if len(ran) > 1 {
				_, err := raw.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now() WHERE failed_at IS NULL")
				check(t, err)
			}
		}
		stats, err := lane.Stats(ctx, db)
		check(t, err)
		if !slices.Equal(ran, []int{1, 2, 1}) || stops != 1 || stats != (Stats{Failed: 1}) {
			t.Fatalf("ran %v, stopped %d times, %+v", ran, stops, stats)
		}
	})
}

// The work of a job whose commit went through mustn't be done again, even if nobody heard.
func TestTransactionWithoutReply(t *testing.T) {
	t.Parallel()
	eachPoll(t, func(t *testing.T, build func(record.DB, Handler) Poll) {
		const lane Queue[int] = "lane"
		direct := pgtest.Postgres(t, Migrations())
		db := pg.Wrap(direct)
		_, err := direct.Exec(t.Context(), "CREATE TABLE receipts(job_id bigint)")
		check(t, err)
		mute := new(muteCommit)
		raw, proxy := pgproxy.Open(t, direct, func(cfg *pgxpool.Config) { cfg.ConnConfig.Tracer = mute })
		mute.proxy = proxy
		t.Cleanup(raw.Close)
		enqueueOne(t, db, lane, 1)
		var runs atomic.Int32
		poll := build(pg.Wrap(raw), lane.HandleTx(func(ctx context.Context, tx record.Tx, id int64, _ int) error {
			runs.Add(1)
			_, err := tx.Exec(ctx, "INSERT INTO receipts VALUES ($1)", id)
			mute.armed.Store(true)
			return err
		}))
		time.AfterFunc(time.Second, proxy.Heal)
		within(t, 20*time.Second, "the poll", func() {
			if _, err := poll(shortLimits(t, 300*time.Millisecond, 300*time.Millisecond)); !errors.Is(err, context.DeadlineExceeded) {
				t.Error(err)
			}
		})
		if worked, err := poll(t.Context()); worked || err != nil {
			t.Error("ran again", err)
		}
		var receipts, pending int
		check(t, direct.QueryRow(t.Context(), "SELECT (SELECT count(*) FROM receipts),(SELECT count(*) FROM grail_jobs.pending)").Scan(&receipts, &pending))
		if runs.Load() != 1 || receipts != 1 || pending != 0 {
			t.Fatalf("ran %d times, %d receipts, %d pending", runs.Load(), receipts, pending)
		}
	})
}

// A claim can expire before its handler starts or while it runs. Only one worker may commit.
func TestExpiredTransactionClaim(t *testing.T) {
	t.Parallel()
	const lane Queue[int] = "lane"
	for _, taken := range []bool{true, false} {
		eachPoll(t, func(t *testing.T, build func(record.DB, Handler) Poll) {
			raw := pgtest.Postgres(t, Migrations())
			db, plain := pg.Wrap(raw), t.Context()
			_, err := raw.Exec(plain, "CREATE TABLE receipts(worker text)")
			check(t, err)
			enqueueOne(t, db, lane, 1)
			handler := func(worker string, during func()) Handler {
				return lane.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, _ int) error {
					during()
					_, insertErr := tx.Exec(ctx, "INSERT INTO receipts VALUES ($1)", worker)
					return insertErr
				})
			}
			second := build(db, handler("second", func() {}))
			steal := func(want bool) {
				if worked, pollErr := second(plain); worked != want || pollErr != nil {
					t.Errorf("second worker: %v, %v", worked, pollErr)
				}
			}
			ctx := WithObserver(plain, func(_ context.Context, e Event) {
				if e.Kind != Claim {
					return
				}
				_, updateErr := raw.Exec(plain, "UPDATE grail_jobs.pending SET available_at=now()")
				check(t, updateErr)
				if taken {
					steal(true)
				}
			})
			_, err = build(db, handler("first", func() { steal(false) }))(ctx)
			if errors.Is(err, ErrClaimLost) != taken {
				t.Error(err)
			}
			var workers string
			check(t, raw.QueryRow(plain, "SELECT string_agg(worker,',') FROM receipts").Scan(&workers))
			if want := map[bool]string{true: "second", false: "first"}[taken]; workers != want {
				t.Errorf("%s committed, want %s", workers, want)
			}
		})
	}
}

// A shutdown can also interrupt what follows the handler. The job then starts over, with
// all its attempts.
func TestGraceExpiresAfterHandler(t *testing.T) {
	t.Parallel()
	const lane Queue[int] = "lane"
	eachPoll(t, func(t *testing.T, build func(record.DB, Handler) Poll) {
		for _, tc := range []struct {
			during   string
			observed bool
		}{{"OnStop", false}, {"OnStop", true}, {"acknowledgement", false}, {"acknowledgement", true}} {
			during := tc.during
			raw := pgtest.Postgres(t, Migrations())
			db := pg.Wrap(raw)
			_, err := raw.Exec(t.Context(), `CREATE FUNCTION wait() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN PERFORM pg_sleep(5); RETURN OLD; END';
 CREATE TRIGGER wait BEFORE DELETE ON grail_jobs.pending FOR EACH ROW EXECUTE FUNCTION wait()`)
			check(t, err)
			enqueueOne(t, db, lane, 1)
			ctx, cancel := context.WithCancelCause(t.Context())
			if tc.observed {
				ctx = WithObserver(ctx, func(context.Context, Event) {})
			}
			runner := Runner[int]{Queue: lane, Attempts: 1, OnStop: func(ctx context.Context, _ record.Tx, _ *int, _ Stop) error {
				cancel(errGraceExpired)
				return ctx.Err()
			}}
			_, pollErr := build(db, runner.HandleTx(func(context.Context, record.Tx, int64, int) error {
				if during == "OnStop" {
					return errors.New("no")
				}
				time.AfterFunc(200*time.Millisecond, func() { cancel(errGraceExpired) })
				return nil
			}))(ctx)
			cancel(nil)
			check(t, pollErr)
			var attempts int
			var ready bool
			check(t, raw.QueryRow(t.Context(), "SELECT attempts,claim_token IS NULL AND failed_at IS NULL AND last_error IS NULL AND available_at<=clock_timestamp() FROM grail_jobs.pending").Scan(&attempts, &ready))
			if attempts != 0 || !ready {
				t.Errorf("%+v: %d attempts used, ready %v", tc, attempts, ready)
			}
		}
	})
}
