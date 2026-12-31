package job

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testcases/pgproxy"
	pgtest "github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
)

// The database goes away just as a handler finishes. The job is saved once it's back, and
// doesn't run again.
func TestFinishedJobIsSavedLater(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		away time.Duration
		cut  func(*testcases.Proxy)
	}{
		{"connections break", 300 * time.Millisecond, (*testcases.Proxy).Drop},
		{"silent for more than one try", 7 * time.Second, (*testcases.Proxy).Freeze},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			db, pool, _, proxy := silentQueue(t, 5)
			const q Queue[int] = "mail"
			enqueueOne(t, db, q, 1)
			runs := 0
			worked, err := pollHandler(t, t.Context(), pool, q.Handle(func(context.Context, int64, int) error {
				runs++
				tt.cut(proxy)
				time.AfterFunc(tt.away, proxy.Heal)
				return nil
			}))
			check(t, err)
			waitUntilSaved(t, db, q)
			if !worked || runs != 1 {
				t.Fatal(worked, runs)
			}
		})
	}
}

// The first save reaches the database, but its reply is lost. Nobody can tell whether it
// was saved, so the attempt says so, and the callback's own writes happen once.
func TestSaveWithLostReply(t *testing.T) {
	t.Parallel()
	direct := pgtest.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	mute := new(muteCommit)
	raw, proxy := pgproxy.Open(t, direct, func(cfg *pgxpool.Config) {
		cfg.ConnConfig.Tracer = mute
		cfg.ConnConfig.ConnectTimeout = 300 * time.Millisecond
	})
	mute.proxy = proxy
	t.Cleanup(raw.Close)
	db, pool := pg.Wrap(direct), pg.Wrap(raw)
	_, err := db.Exec(ctx, "CREATE TABLE stopped (job_id bigint)")
	check(t, err)
	const q Queue[int] = "mail"
	enqueueOne(t, db, q, 1)
	var stops atomic.Int32
	r := Runner[int]{Queue: q, Attempts: 1, OnStop: func(ctx context.Context, tx record.Tx, _ *int, s Stop) error {
		if _, insertErr := tx.Exec(ctx, "INSERT INTO stopped VALUES ($1)", s.JobID); insertErr != nil {
			return insertErr
		}
		if stops.Add(1) == 1 {
			mute.armed.Store(true)
			time.AfterFunc(6*time.Second, proxy.Heal)
		}
		return nil
	}}
	_, err = pollHandler(t, ctx, pool, r.Handle(func(context.Context, int64, int) error { return errors.New("refused") }))
	if _, unsaved := errors.AsType[*jobrun.UnsavedError](err); !unsaved {
		t.Fatalf("got %v, want an unsaved result", err)
	}
	var rows int
	check(t, record.ScanRow(ctx, db, "SELECT count(*) FROM stopped", nil, &rows))
	stats, err := q.Stats(ctx, db)
	check(t, err)
	if rows != 1 || stats.Failed != 1 {
		t.Fatalf("%d callbacks saved, %+v", rows, stats)
	}
	for _, e := range *events {
		if e.Kind == Failed || e.Kind == Completed {
			t.Fatalf("reported %s without knowing it", e.Kind)
		}
	}
}

// A replacement took the job while its first worker couldn't save. The late result
// changes nothing.
func TestSaveAfterReplacement(t *testing.T) {
	t.Parallel()
	db, pool, _, proxy := silentQueue(t, 5)
	const q Queue[int] = "mail"
	enqueueOne(t, db, q, 1)
	_, err := pollHandler(t, t.Context(), pool, q.Handle(func(ctx context.Context, id int64, _ int) error {
		proxy.Drop()
		_, takeErr := db.Exec(ctx, "UPDATE grail_jobs.pending SET claim_token='other' WHERE id=$1", id)
		time.AfterFunc(300*time.Millisecond, proxy.Heal)
		return takeErr
	}))
	if _, unsaved := errors.AsType[*jobrun.UnsavedError](err); !unsaved || !errors.Is(err, ErrClaimLost) {
		t.Fatal(err)
	}
	var token string
	check(t, record.ScanRow(t.Context(), db, "SELECT claim_token FROM grail_jobs.pending", nil, &token))
	if token != "other" {
		t.Fatal(token)
	}
}

// Each try starts from what was decided. Without that, a named rule would count one
// failure several times and give up early.
func TestSQLiteSavesOneDecision(t *testing.T) {
	t.Parallel()
	db, other := openQueue(t)
	ctx := t.Context()
	check(t, enqueue(ctx, db, "mail", []byte("1")))
	_, err := db.ExecContext(ctx, `UPDATE grail_jobs_pending SET retry_counts='{"busy":1}'`)
	check(t, err)
	busy := errors.New("busy")
	runs := 0
	r := Runner[int]{Queue: "mail", Rules: []Rule[int]{{
		Name: "busy", Attempts: 9, Match: func(err error) bool { return errors.Is(err, busy) }, Wait: Fixed(0, 0),
	}}}
	_, err = pollHandler(t, ctx, sqlite.Wrap(db), r.Handle(func(context.Context, int64, int) error {
		runs++
		lock, beginErr := other.BeginTx(ctx, nil) // The test's context, which outlives the handler's.
		check(t, beginErr)
		time.AfterFunc(7*time.Second, func() { _ = lock.Rollback() })
		return busy
	}))
	if !errors.Is(err, busy) || runs != 1 {
		t.Fatal(runs, err)
	}
	var counts sql.NullString
	var token sql.NullString
	check(t, db.QueryRowContext(ctx, "SELECT retry_counts,token FROM grail_jobs_pending").Scan(&counts, &token))
	if counts.String != `{"busy":2}` || token.Valid {
		t.Fatalf("saved counts %s, token %v", counts.String, token)
	}
}

// A callback fails, and then the save that would keep the job as a failure fails too. The
// next try starts from the rule's decision again, so the job is discarded.
func TestLostCallbackFailure(t *testing.T) {
	t.Parallel()
	db := pg.Wrap(pgtest.Postgres(t, Migrations()))
	ctx, events := captureEvents(t)
	_, err := db.Exec(ctx, `CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'conflict' USING ERRCODE='40001'; END $$;
CREATE TRIGGER refuse BEFORE UPDATE OF failed_at ON grail_jobs.pending FOR EACH ROW
 WHEN (NEW.failed_at IS NOT NULL) EXECUTE FUNCTION refuse()`)
	check(t, err)
	const q Queue[int] = "mail"
	enqueueOne(t, db, q, 1)
	calls := 0
	r := Runner[int]{Queue: q, Rules: []Rule[int]{{
		Match: func(error) bool { return true }, Discard: true,
		Handle: func(context.Context, record.Tx, *int, Stop) error {
			if calls++; calls > 1 {
				return nil
			}
			return errors.New("first call fails")
		},
	}}}
	_, err = pollHandler(t, ctx, db, r.Handle(func(context.Context, int64, int) error { return errors.New("gone") }))
	stats, statsErr := q.Stats(ctx, db)
	check(t, statsErr)
	if err != nil || calls != 2 || stats != (Stats{}) || (*events)[len(*events)-1].Kind != Discarded {
		t.Fatalf("%v after %d calls, %+v, %v", err, calls, stats, *events)
	}
}

// A save that can't work says that the handler had finished, on the first try too. A
// transaction's work is rolled back with its result, so there the error stays as it is.
func TestRefusedSave(t *testing.T) {
	t.Parallel()
	db, _ := openQueue(t)
	ctx := t.Context()
	_, err := db.ExecContext(ctx, `CREATE TRIGGER refuse BEFORE UPDATE ON grail_jobs_pending WHEN new.last_error IS NOT NULL BEGIN SELECT RAISE(ABORT,'refused'); END`)
	check(t, err)
	check(t, enqueue(ctx, db, "external", []byte("1")))
	check(t, enqueue(ctx, db, "shared", []byte("1")))
	failed := errors.New("failed")
	const external, shared Queue[int] = "external", "shared"
	for _, tt := range []struct {
		h    Handler
		want bool
	}{
		{external.Handle(func(context.Context, int64, int) error { return failed }), true},
		{shared.HandleTx(func(context.Context, record.Tx, int64, int) error { return failed }), false},
	} {
		_, err = pollHandler(t, ctx, sqlite.Wrap(db), tt.h)
		if _, unsaved := errors.AsType[*jobrun.UnsavedError](err); err == nil || unsaved != tt.want || !strings.Contains(err.Error(), "refused") {
			t.Errorf("unsaved is %v, want %v: %v", unsaved, tt.want, err)
		}
	}
}

func TestSaveUntil(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		for claim, want := range map[time.Duration]time.Duration{-time.Second: 5 * time.Second, time.Second: 5 * time.Second, 40 * time.Second: 40 * time.Second} {
			if got := (limits{}).saveUntil(now.Add(claim)).Sub(now); got != want {
				t.Errorf("a claim with %v left gets %v, want %v", claim, got, want)
			}
		}
	})
}

func pollHandler(t *testing.T, ctx context.Context, db record.DB, h Handler) (bool, error) {
	t.Helper()
	poll, err := h.Poll(db)
	check(t, err)
	return poll(ctx)
}
