//go:build soak

package web

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
)

func TestSoak(t *testing.T) {
	const jobs job.Queue[int] = "refresh"
	if target := os.Getenv("GRAIL_KILL_STORE_WORKER"); target != "" {
		pool, openErr := pgxpool.New(t.Context(), target)
		if openErr != nil {
			t.Fatal(openErr)
		}
		defer pool.Close()
		ran, err := jobs.WorkOneTx(t.Context(), pool, func(ctx context.Context, tx pgx.Tx, _ int64, n int) error {
			if err := (cache.Postgres{DB: tx}).Set(ctx, strconv.Itoa(n), []byte("uncommitted"), 0); err != nil {
				return err
			}
			return testcases.AwaitKill(ctx)
		})
		t.Fatalf("worker exited before crash: ran=%t err=%v", ran, err)
	}
	db := testdb.Postgres(t, os.DirFS("../db/migrate"), cache.Migrations())
	product, createErr := inventory.Products.Create(t.Context(), db, inventory.Products.Name.Set("Tea"), inventory.Products.InventoryCount.Set(1))
	if createErr != nil {
		t.Fatal(createErr)
	}
	path := fmt.Sprintf("/products/%d", product.ID)
	values := cache.Postgres{DB: db}
	var sequence, crashes int
	refresh := func(ctx context.Context, _ string) error {
		sequence++
		key := strconv.Itoa(sequence)
		opts := job.Options{Concurrency: job.Concurrency{Key: "store-refresh", Limit: 1}}
		if err := jobs.SubmitWith(ctx, db, sequence, opts); err != nil {
			return err
		}
		if sequence%3000 == 1 {
			if err := testcases.KillChild(ctx, "TestSoak", "GRAIL_KILL_STORE_WORKER="+db.Config().ConnString()); err != nil {
				return err
			}
			// Process exit can precede PostgreSQL dropping the writer's row
			// lock. Wait within this round's deadline, then require the very
			// first SKIP LOCKED poll to reclaim the original untouched job.
			var ready bool
			if err := db.QueryRow(ctx, `SELECT claim_token IS NULL AND attempts=0 AND NOT blocked AND failed_at IS NULL
                FROM grail_jobs.pending WHERE queue=$1 AND payload=to_jsonb($2::bigint) FOR UPDATE`, string(jobs), sequence).Scan(&ready); err != nil {
				return fmt.Errorf("waiting for job %d rollback: %w", sequence, err)
			}
			if !ready {
				return fmt.Errorf("job %d retained its attempted claim after rollback", sequence)
			}
			if _, found, readErr := values.Get(ctx, key); readErr != nil {
				return readErr
			} else if found {
				return fmt.Errorf("uncommitted cache entry after job %d crashed", sequence)
			}
			crashes++
		}
		ran, err := jobs.WorkOneTx(ctx, db, func(ctx context.Context, tx pgx.Tx, _ int64, n int) error {
			if n != sequence {
				return fmt.Errorf("job %d, want %d", n, sequence)
			}
			return (cache.Postgres{DB: tx}).Set(ctx, key, []byte(key), 0)
		})
		if err != nil {
			return err
		}
		if !ran {
			return fmt.Errorf("job %d was not claimed", sequence)
		}
		data, found, err := values.Get(ctx, key)
		if err != nil {
			return err
		}
		if !found || string(data) != key {
			return fmt.Errorf("job %d committed without the expected cache value", sequence)
		}
		_, err = values.Prune(ctx, cache.Limits{MaxEntries: 32}, 16)
		return err
	}
	testcases.Soak(t, Routes(db), []string{"/products", path, path + "/edit"}, nil,
		testcases.SoakTask{Name: "cache worker", Run: refresh})
	t.Logf("%d jobs, %d worker kills", sequence, crashes)
	var entries, pending, keys int
	err := db.QueryRow(t.Context(), `SELECT count(*), (SELECT count(*) FROM grail_jobs.pending),
	    (SELECT count(*) FROM grail_jobs.key_limits) FROM grail_cache.entries`).Scan(&entries, &pending, &keys)
	if err != nil || entries > 32 || pending != 0 || keys > 1 {
		t.Fatal("retained entries, jobs, limits", entries, pending, keys, err)
	}
}
