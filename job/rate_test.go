package job

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func setRate(t *testing.T, db record.DB, set string, args ...any) {
	t.Helper()
	table := "grail_jobs.rates"
	if isSQLite(db) {
		table = "grail_jobs_rates"
	}
	n, err := db.Exec(t.Context(), "UPDATE "+table+" SET "+set, args...)
	check(t, err)
	if n != 1 {
		t.Fatalf("changed %d rates", n)
	}
}

// refused returns how long a caller has to wait, or 0 if there was room.
func refused(t *testing.T, err error) time.Duration {
	t.Helper()
	if err == nil {
		return 0
	}
	full, ok := errors.AsType[*RateError](err)
	if !ok {
		t.Fatal(err)
	}
	return time.Until(full.Until)
}

func near(got, want time.Duration) bool { return got > want-5*time.Second && got < want+time.Second }

// inJob makes a call as a job would.
func inJob(ctx context.Context) context.Context {
	return context.WithValue(ctx, executionKey{}, Execution{Queue: "orders", JobID: 1})
}

func TestRate(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		shop := Rate{Name: "shop", Max: 4, Per: 4 * time.Hour}
		check(t, shop.Take(ctx, db))
		check(t, shop.TakeN(ctx, db, 3))
		check(t, Rate{Name: "other", Max: 1, Per: time.Hour}.Take(ctx, db))
		_, err := db.Exec(ctx, map[bool]string{true: "DELETE FROM grail_jobs_rates WHERE name='other'", false: "DELETE FROM grail_jobs.rates WHERE name='other'"}[isSQLite(db)])
		check(t, err)
		// A web page that is refused doesn't push back the jobs.
		for range 3 {
			if wait := refused(t, shop.Take(ctx, db)); !near(wait, time.Hour) {
				t.Fatal(wait)
			}
		}
		if wait := refused(t, shop.TakeN(ctx, db, 2)); !near(wait, 2*time.Hour) {
			t.Fatal(wait)
		}
		for i := range 3 {
			if wait := refused(t, shop.Take(inJob(ctx), db)); !near(wait, time.Duration(i+1)*time.Hour) {
				t.Fatalf("job %d waits %v", i, wait)
			}
		}
		// An hour later there's room for one.
		setRate(t, db, "full_us=full_us-3600000000, retry_us=retry_us-3600000000")
		check(t, shop.Take(ctx, db))
		if wait := refused(t, shop.Take(inJob(ctx), db)); !near(wait, 3*time.Hour) {
			t.Fatal(wait)
		}
	})
}

// Whatever the numbers are, Max calls fit and one more doesn't.
func TestRateRounding(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		for _, r := range []Rate{{"thirds", 3, time.Hour}, {"sevenths", 7, time.Hour + time.Microsecond}, {"one", 1, time.Hour}, {"many", 60, 60*time.Hour + 59*time.Microsecond}} {
			for range r.Max {
				check(t, r.Take(t.Context(), db))
			}
			if refused(t, r.Take(t.Context(), db)) == 0 {
				t.Errorf("%s has room for more than %d", r.Name, r.Max)
			}
		}
	})
	for _, r := range []Rate{{"fast", 6, 10 * time.Microsecond}, {"odd", 1, 1500 * time.Nanosecond}} {
		if step, err := r.step(); step != 2 || err != nil {
			t.Error(r.Name, step, err)
		}
	}
}

func TestRateTogether(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		shop := Rate{Name: "shop", Max: 10, Per: time.Hour}
		var taken atomic.Int32
		var calls sync.WaitGroup
		for range 8 {
			calls.Go(func() {
				for range 5 {
					err := shop.Take(t.Context(), db)
					if _, full := errors.AsType[*RateError](err); err != nil && !full {
						t.Error(err)
					} else if err == nil {
						taken.Add(1)
					}
				}
			})
		}
		calls.Wait()
		if taken.Load() != 10 {
			t.Fatalf("%d calls went through, want 10", taken.Load())
		}
	})
}

// The clock was set back, or a deploy made Per smaller.
func TestRateCorrectsItself(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := inJob(t.Context())
		slow, fast := Rate{Name: "shop", Max: 2, Per: 48 * time.Hour}, Rate{Name: "shop", Max: 2, Per: 2 * time.Hour}
		check(t, slow.TakeN(ctx, db, 2))
		for range 5 {
			refused(t, slow.Take(ctx, db))
		}
		if wait := refused(t, fast.Take(ctx, db)); !near(wait, time.Hour) {
			t.Fatal(wait)
		}
		setRate(t, db, "full_us=full_us-3600000000, retry_us=retry_us-3600000000")
		check(t, fast.Take(ctx, db))
	})
}

// Jobs that were given a time and never came mustn't push back later ones for good.
func TestRateForgetsUnusedTimes(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := inJob(t.Context())
		shop := Rate{Name: "shop", Max: 10, Per: 10 * time.Hour}
		check(t, shop.TakeN(ctx, db, 10))
		for range 50 {
			refused(t, shop.Take(ctx, db))
		}
		// Five hours later half of it is free, and someone notices.
		setRate(t, db, "full_us=full_us-18000000000, retry_us=retry_us-18000000000")
		check(t, shop.Take(ctx, db))
		check(t, shop.TakeN(ctx, db, 4))
		if wait := refused(t, shop.Take(ctx, db)); !near(wait, time.Hour) {
			t.Fatal(wait)
		}
	})
}

// A job that comes at its time finds room, and those still waiting keep their times.
func TestRateKeepsTimesInUse(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := inJob(t.Context())
		one := Rate{Name: "one", Max: 1, Per: time.Hour}
		check(t, one.Take(ctx, db))
		for range 5 {
			refused(t, one.Take(ctx, db))
		}
		setRate(t, db, "full_us=full_us-3600000000, retry_us=retry_us-3600000000")
		check(t, one.Take(ctx, db))
		if wait := refused(t, one.Take(ctx, db)); !near(wait, 5*time.Hour) {
			t.Fatal(wait)
		}
	})
}

func TestRateInJobs(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const q Queue[int] = "orders"
		shop := Rate{Name: "shop", Max: 2, Per: 2 * time.Hour}
		var ran []int
		handler := q.Handle(func(ctx context.Context, _ int64, n int) error {
			// Inside Once a refusal leaves no mark, and the job can come back.
			return Once(ctx, db, fmt.Sprint("order:", n), func(ctx context.Context) error {
				if err := shop.Take(ctx, db); err != nil {
					return err
				}
				ran = append(ran, n)
				return nil
			})
		})
		for n := range 3 {
			check(t, q.Submit(ctx, db, n))
		}
		for range 3 {
			if worked, err := pollHandler(t, ctx, db, handler); !worked || err != nil {
				t.Fatal(worked, err)
			}
		}
		if w := waitingJob(t, db); w.attempts != 0 || w.failed || w.seconds < 3590 || w.seconds > 3601 {
			t.Fatalf("%+v", w)
		}
		setRate(t, db, "full_us=0")
		dueNow(t, db)
		if _, err := pollHandler(t, ctx, db, handler); err != nil || !slices.Equal(ran, []int{0, 1, 2}) {
			t.Fatal(ran, err)
		}
	})
}

func TestRateRefusesMistakes(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		good := Rate{Name: "shop", Max: 2, Per: time.Minute}
		gone, cancel := context.WithCancel(ctx)
		cancel()
		for name, err := range map[string]error{
			"no name":      Rate{Max: 1, Per: time.Second}.Take(ctx, db),
			"no Max":       Rate{Name: "a", Per: time.Second}.Take(ctx, db),
			"no Per":       Rate{Name: "a", Max: 1}.Take(ctx, db),
			"too fast":     Rate{Name: "a", Max: 2, Per: time.Microsecond}.Take(ctx, db),
			"too slow":     Rate{Name: "a", Max: 1, Per: 400 * 24 * time.Hour}.Take(ctx, db),
			"none":         good.TakeN(ctx, db, 0),
			"too many":     good.TakeN(ctx, db, 3),
			"no database":  good.Take(ctx, nil),
			"transaction":  db.Transaction(ctx, func(tx record.Tx) error { return good.Take(ctx, tx) }),
			"HandleTx":     good.Take(inTransaction(ctx), db),
			"lost context": good.Take(gone, db),
		} {
			if _, full := errors.AsType[*RateError](err); err == nil || full {
				t.Errorf("%s: %v", name, err)
			}
		}
	})
}

// The clock is read once the row is free. A caller that waited an hour for it must not count
// from before: it could undo what others took in the meantime.
func TestRateReadsClockLate(t *testing.T) {
	t.Parallel()
	pool := testdb.Postgres(t, Migrations())
	db := pg.Wrap(pool)
	ctx := t.Context()
	quick := Rate{Name: "quick", Max: 1, Per: 500 * time.Millisecond}
	check(t, quick.Take(ctx, db))
	tx, err := pool.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	_, err = tx.Exec(ctx, "SELECT FROM grail_jobs.rates FOR UPDATE")
	check(t, err)
	taken := make(chan error, 1)
	go func() { taken <- quick.Take(ctx, db) }()
	waits := false
	for range 200 {
		check(t, pool.QueryRow(ctx, "SELECT EXISTS(SELECT FROM pg_stat_activity WHERE wait_event_type='Lock' AND query LIKE '%grail_jobs.rates%' AND datname=current_database())").Scan(&waits))
		if waits {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !waits {
		t.Fatal("the second caller never waited for the row")
	}
	_, err = tx.Exec(ctx, "SELECT pg_sleep(0.6)")
	check(t, err)
	check(t, tx.Commit(ctx))
	check(t, <-taken)
}

// SQLite waits for the writer before it reads the clock.
func TestRateReadsClockLateSQLite(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		if !isSQLite(db) {
			return
		}
		ctx := t.Context()
		quick := Rate{Name: "quick", Max: 1, Per: 500 * time.Millisecond}
		check(t, quick.Take(ctx, db))
		taken := make(chan error, 1)
		check(t, db.Transaction(ctx, func(tx record.Tx) error {
			if _, err := tx.Exec(ctx, "UPDATE grail_jobs_rates SET wait_us=0"); err != nil {
				return err
			}
			go func() { taken <- quick.Take(ctx, db) }()
			time.Sleep(700 * time.Millisecond)
			return nil
		}))
		check(t, <-taken)
	})
}

// The first call of another worker hangs and then fails. This one made its row in the meantime.
func TestRateFirstCallAfterFailure(t *testing.T) {
	t.Parallel()
	pool := testdb.Postgres(t, Migrations())
	db, ctx := pg.Wrap(pool), t.Context()
	tx, err := pool.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	_, err = tx.Exec(ctx, "INSERT INTO grail_jobs.rates VALUES('slow',0,0,-1)")
	check(t, err)
	slow := Rate{Name: "slow", Max: 1, Per: 2 * time.Second}
	taken := make(chan error, 1)
	go func() { taken <- slow.Take(ctx, db) }()
	_, err = tx.Exec(ctx, "SELECT pg_sleep(1.5)")
	check(t, err)
	check(t, tx.Rollback(ctx))
	check(t, <-taken)
	if wait := refused(t, slow.Take(ctx, db)); wait < time.Second {
		t.Fatalf("the next call waits only %v", wait)
	}
}

func TestRateWaitsAtMostACentury(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := inJob(t.Context())
		yearly := Rate{Name: "yearly", Max: 1, Per: maxRatePer}
		check(t, yearly.Take(ctx, db))
		refused(t, yearly.Take(ctx, db))
		setRate(t, db, "retry_us=full_us*100")
		if wait := refused(t, yearly.Take(ctx, db)); wait < 99*365*24*time.Hour {
			t.Fatal(wait)
		}
	})
}
