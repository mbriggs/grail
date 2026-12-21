package upgrade_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/migrate"
)

// Give each component its own version range in one shared application history.
func scripts(t *testing.T) fs.FS {
	t.Helper()
	files := fstest.MapFS{}
	for i, src := range []fs.FS{job.Migrations(), cache.Migrations(), cable.Migrations()} {
		names, err := fs.Glob(src, "*.sql")
		if err != nil || len(names) == 0 {
			t.Fatal(names, err)
		}
		for _, name := range names {
			data, err := fs.ReadFile(src, name)
			if err != nil {
				t.Fatal(err)
			}
			files[fmt.Sprintf("%d%s", i+1, name)] = &fstest.MapFile{Data: data}
		}
	}
	return files
}

// The candidate raises the limit while old work is waiting. The old
// binary then enqueues with its original limit before it exits.
func orderOptions(id string) job.Options {
	limit := int32(1)
	if id == "candidate" {
		limit = 2
	}
	return job.Options{Concurrency: job.Concurrency{Key: "shop", Limit: limit}}
}

func orders(chain bool) []string {
	want := []string{"prior", "candidate", "overlap"}
	if chain {
		return append([]string{"ancestor"}, want...)
	}
	return want
}

func checkReservations(t *testing.T, stats queueStats, want []string, done int) {
	t.Helper()
	// Existing reservations survive a decrease. No waiter can replace
	// the first completion while the second reservation is still held.
	ready := int64(1)
	if done == 0 {
		ready = 2
	}
	if done == len(want) {
		ready = 0
	}
	stats.Latency = 0
	if stats != (queueStats{Ready: ready, Blocked: int64(len(want)-done) - ready}) {
		t.Fatalf("after %d of %d jobs: %+v", done, len(want), stats)
	}
}

// The oldest writer leaves one failed attempt and one job scheduled far
// in the future. No newer worker may claim either until the operator
// retries the failure and the scheduler reaches the persisted deadline.
type deferredJobs struct {
	enqueue func(time.Time) error
	stats   func() (queueStats, error)
	perform func(func(context.Context, int64, string) error) (bool, error)
	retry   func() error
	advance func(time.Time) (int, error)
}

func (q deferredJobs) handover(t *testing.T, phase string, chain bool) {
	t.Helper()
	deadline := time.Date(2104, 2, 29, 19, 45, 0, 123000000, time.UTC)
	check := func(want queueStats) {
		t.Helper()
		got, err := q.stats()
		got.Latency = 0
		if err != nil || got != want {
			t.Fatalf("%s deferred jobs: got %+v, want %+v: %v", phase, got, want, err)
		}
	}
	poll := func(want string, result error) {
		t.Helper()
		var value string
		ran, err := q.perform(func(_ context.Context, _ int64, payload string) error { value = payload; return result })
		if ran != (want != "") || value != want || !errors.Is(err, result) {
			t.Fatalf("%s ran=%t payload=%q, want %q: %v", phase, ran, value, want, err)
		}
	}
	if phase == "ancestor" || phase == "old" && !chain || phase == "pool" {
		if err := q.enqueue(deadline); err != nil {
			t.Fatal(err)
		}
		poll("parked", errors.New("temporarily unavailable"))
	}
	check(queueStats{Scheduled: 1, Failed: 1})
	poll("", nil)
	if phase != "cutover" && phase != "pool" {
		return
	}
	if err := q.retry(); err != nil {
		t.Fatal(err)
	}
	check(queueStats{Ready: 1, Scheduled: 1})
	poll("parked", nil)
	check(queueStats{Scheduled: 1})
	if n, err := q.advance(deadline); err != nil || n != 1 {
		t.Fatalf("advanced %d scheduled jobs: %v", n, err)
	}
	poll("scheduled", nil)
	check(queueStats{})
}

func postgresDeferred(ctx context.Context, db *pgxpool.Pool) deferredJobs {
	const queue job.Queue[string] = "deferred"
	worker := job.Runner[string]{Queue: queue, Rules: []job.Rule[string]{{Name: "park", Attempts: 1, Match: func(error) bool { return true }}}}
	return deferredJobs{
		enqueue: func(deadline time.Time) error {
			return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
				if err := queue.EnqueueWith(ctx, postgresTx(tx), "scheduled", job.Options{At: deadline}); err != nil {
					return err
				}
				return queue.Enqueue(ctx, postgresTx(tx), "parked")
			})
		},
		stats: func() (queueStats, error) { return queueAdmin(queue).Stats(ctx, postgresDB(db)) },
		perform: func(handler func(context.Context, int64, string) error) (bool, error) {
			poll, pollErr := job.Select(db, nil, worker.Handle(handler))
			if pollErr != nil {
				return false, pollErr
			}
			return poll(ctx)
		},
		retry: func() error {
			failures, err := queueAdmin(queue).Failures(ctx, postgresDB(db), 0, 2)
			if err != nil || len(failures) != 1 || failures[0].Attempts != 1 {
				return fmt.Errorf("parked job %+v: %v", failures, err)
			}
			n, err := queueAdmin(queue).Retry(ctx, db, failures[0].ID)
			if err != nil || n != 1 {
				return fmt.Errorf("retried %d jobs: %v", n, err)
			}
			return nil
		},
		advance: func(at time.Time) (int, error) {
			changed, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=clock_timestamp() WHERE queue=$1 AND available_at=$2", string(queue), at)
			if err != nil {
				return 0, err
			}
			return int(changed.RowsAffected()), nil
		},
	}
}

func TestPostgresUpgrade(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	url := os.Getenv("GRAIL_UPGRADE_URL")
	if url == "" {
		t.Fatal("missing disposable GRAIL_UPGRADE_URL")
	}
	migrations := scripts(t)
	// Advisory locks need a direct backend. The read-only history check and
	// all subsequent application work may use transaction pooling.
	runner := migrate.Runner{URL: url, Sources: []fs.FS{migrations}}
	check(runner.Migrate(ctx))
	if pool := os.Getenv("GRAIL_UPGRADE_POOL"); pool != "" {
		url = pool
	}
	cfg, err := pgxpool.ParseConfig(url)
	check(err)
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeCacheDescribe
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	check(err)
	defer db.Close()
	check(runner.Check(ctx))
	key, err := os.ReadFile("key")
	check(err)
	ring, err := cache.NewKeyring(key)
	check(err)
	values := cache.Typed(cache.Postgres{DB: db}, cache.Text[string]{}).Encrypted(ring)
	log := cable.Postgres{DB: postgresDB(db)}
	const queue job.Queue[string] = "orders"
	write := func(id string) {
		t.Helper()
		check(values.Set(ctx, id, id, 0))
		check(pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			pos, err := (cable.Postgres{DB: postgresDB(tx)}).Broadcast(ctx, "orders", []byte(id))
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "INSERT INTO orders VALUES($1,$2)", id, pos); err != nil {
				return err
			}
			return queue.EnqueueWith(ctx, postgresTx(tx), id, orderOptions(id))
		}))
	}
	read := func(id string) {
		t.Helper()
		var pos int64
		check(db.QueryRow(ctx, "SELECT position FROM orders WHERE id=$1", id).Scan(&pos))
		messages, err := log.Read(ctx, "orders", pos-1, 1)
		check(err)
		checkCache(t, ctx, values, id)
		if len(messages) != 1 || messages[0].Position != pos || string(messages[0].Payload) != id {
			t.Fatalf("lost PostgreSQL state for %q", id)
		}
	}
	phase := os.Getenv("PHASE")
	chain := os.Getenv("UPGRADE_CHAIN") == "1"
	if phase == "pool" || phase == "ancestor" || (phase == "old" && !chain) {
		_, err := db.Exec(ctx, "CREATE TABLE orders(id text PRIMARY KEY,position bigint NOT NULL)")
		check(err)
	}
	postgresDeferred(ctx, db).handover(t, phase, chain)
	switch phase {
	case "ancestor":
		write("ancestor")
	case "old":
		if chain {
			read("ancestor")
		}
		write("prior")
		check(os.WriteFile(t.Name()+".ready", nil, 0600))
		for {
			var found bool
			check(db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM orders WHERE id='candidate')").Scan(&found))
			if found {
				break
			}
			time.Sleep(30 * time.Millisecond)
		}
		read("candidate")
		write("overlap")
	case "new":
		read("prior")
		write("candidate")
	case "cutover", "pool":
		check(values.Set(ctx, "after-cutover", "current", 0))
		current, found, cacheErr := values.Get(ctx, "after-cutover")
		check(cacheErr)
		if !found || current != "current" {
			t.Fatal("lost current format")
		}
		want := orders(chain)
		if phase == "pool" {
			for _, id := range want {
				write(id)
			}
		}
		for i, id := range want {
			read(id)
			stats, err := queueAdmin(queue).Stats(ctx, postgresDB(db))
			check(err)
			checkReservations(t, stats, want, i)
			poll, pollErr := job.Select(db, nil, job.Runner[string]{Queue: queue}.Handle(func(_ context.Context, _ int64, got string) error {
				if got != id {
					return fmt.Errorf("got %q want %q", got, id)
				}
				return nil
			}))
			if pollErr != nil {
				t.Fatal(pollErr)
			}
			worked, err := poll(ctx)
			check(err)
			if !worked {
				t.Fatal("lost job", id)
			}
		}
		stats, err := queueAdmin(queue).Stats(ctx, postgresDB(db))
		check(err)
		checkReservations(t, stats, want, len(want))
	default:
		t.Fatal("missing PHASE")
	}
}

func currentReader() bool {
	phase := os.Getenv("PHASE")
	return phase == "new" || phase == "cutover"
}

// Only persisted business data crosses this format boundary. Both readers
// must reject incompatible entries and accept entries from their own writer.
func checkCache(t *testing.T, ctx context.Context, values cache.Values[string], id string) {
	t.Helper()
	value, found, err := values.Get(ctx, id)
	if os.Getenv("PHASE") != "pool" && currentReader() != (id == "candidate") {
		if !errors.Is(err, cache.ErrDecryption) || found || value != "" {
			t.Fatalf("expected cache format rejection for %q: %v, found %t", id, err, found)
		}
		return
	}
	if err != nil || !found || value != id {
		t.Fatalf("cache mismatch for %q: %v", id, err)
	}
}
