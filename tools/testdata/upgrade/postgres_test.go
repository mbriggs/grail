package upgrade_test

import (
	"context"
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
	// A candidate sharing the cache with an older reader must retain
	// that reader's wire format until all prior processes have stopped.
	if os.Getenv("PHASE") == "new" {
		if legacy, ok := any(ring).(interface{ WithLegacyWrites() cache.Keyring }); ok {
			ring = legacy.WithLegacyWrites()
		}
	}
	values := cache.Typed(cache.Postgres{DB: db}, cache.Text[string]{}).Encrypted(ring)
	log := cable.Postgres{DB: db}
	const queue job.Queue[string] = "orders"
	write := func(id string) {
		t.Helper()
		check(values.Set(ctx, id, id, 0))
		check(pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			pos, err := (cable.Postgres{DB: tx}).Broadcast(ctx, "orders", []byte(id))
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "INSERT INTO orders VALUES($1,$2)", id, pos); err != nil {
				return err
			}
			return queue.EnqueueWith(ctx, tx, id, job.Options{Concurrency: job.Concurrency{Key: "shop", Limit: 1}})
		}))
	}
	read := func(id string) {
		t.Helper()
		var pos int64
		check(db.QueryRow(ctx, "SELECT position FROM orders WHERE id=$1", id).Scan(&pos))
		messages, err := log.Read(ctx, "orders", pos-1, 1)
		check(err)
		value, found, err := values.Get(ctx, id)
		check(err)
		if !found || value != id || len(messages) != 1 || messages[0].Position != pos || string(messages[0].Payload) != id {
			t.Fatalf("lost PostgreSQL state for %q", id)
		}
	}
	phase := os.Getenv("PHASE")
	chain := os.Getenv("UPGRADE_CHAIN") == "1"
	if phase == "pool" || phase == "ancestor" || (phase == "old" && !chain) {
		_, err := db.Exec(ctx, "CREATE TABLE orders(id text PRIMARY KEY,position bigint NOT NULL)")
		check(err)
	}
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
		want := []string{"prior", "candidate", "overlap"}
		if chain {
			want = append([]string{"ancestor"}, want...)
		}
		if phase == "pool" {
			for _, id := range want {
				write(id)
			}
		}
		for i, id := range want {
			read(id)
			stats, err := queue.Admin().Stats(ctx, db)
			check(err)
			if stats.Ready != 1 || int(stats.Blocked) != len(want)-i-1 {
				t.Fatalf("lost concurrency limit before %s: %+v", id, stats)
			}
			worked, err := queue.PerformOne(ctx, db, func(_ context.Context, _ int64, got string) error {
				if got != id {
					return fmt.Errorf("got %q want %q", got, id)
				}
				return nil
			})
			check(err)
			if !worked {
				t.Fatal("lost job", id)
			}
		}
		stats, err := queue.Admin().Stats(ctx, db)
		check(err)
		if stats.Ready != 0 || stats.Blocked != 0 {
			t.Fatal("jobs remain", stats)
		}
	default:
		t.Fatal("missing PHASE")
	}
}
