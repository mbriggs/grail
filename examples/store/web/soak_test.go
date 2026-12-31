//go:build soak

package web

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestSoak(t *testing.T) {
	const jobs job.Queue[int] = "refresh"
	if target := os.Getenv("GRAIL_KILL_STORE_WORKER"); target != "" {
		pool, openErr := pgxpool.New(t.Context(), target)
		if openErr != nil {
			t.Fatal(openErr)
		}
		defer pool.Close()
		poll, pollErr := jobs.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, n int) error {
			if err := (cache.Store{DB: tx}).Set(ctx, strconv.Itoa(n), []byte("uncommitted"), 0); err != nil {
				return err
			}
			return testcases.AwaitKill(ctx)
		}).Poll(pg.Wrap(pool))
		if pollErr != nil {
			t.Fatal(pollErr)
		}
		ran, err := poll(t.Context())
		t.Fatalf("worker exited before crash: ran=%t err=%v", ran, err)
	}
	db := testdb.Postgres(t, os.DirFS("../db/migrate"), cache.Migrations())
	records := pg.Wrap(db)
	product, createErr := inventory.Products.Create(t.Context(), records, inventory.Products.Name.Set("Tea"), inventory.Products.InventoryCount.Set(1))
	if createErr != nil {
		t.Fatal(createErr)
	}
	path := fmt.Sprintf("/products/%d", product.ID)
	values := cache.Store{DB: records}
	var sequence, crashes int
	refresh := func(ctx context.Context, _ string) error {
		sequence++
		key := strconv.Itoa(sequence)
		opts := job.Options{Concurrency: job.Concurrency{Key: "store-refresh", Limit: 1}}
		if err := jobs.SubmitWith(ctx, records, sequence, opts); err != nil {
			return err
		}
		if sequence%3000 == 1 {
			if err := testcases.KillChild(ctx, "TestSoak", "GRAIL_KILL_STORE_WORKER="+db.Config().ConnString()); err != nil {
				return err
			}
			// Process exit can precede PostgreSQL dropping the writer's row lock. Wait
			// within this round's deadline. The work is undone, but the attempt counts,
			// and the claim keeps the job until it runs out.
			var kept bool
			if err := db.QueryRow(ctx, `SELECT claim_token IS NOT NULL AND available_at>clock_timestamp() AND attempts=1 AND failed_at IS NULL
                FROM grail_jobs.pending WHERE queue=$1 AND payload=to_jsonb($2::bigint) FOR UPDATE`, string(jobs), sequence).Scan(&kept); err != nil {
				return fmt.Errorf("waiting for job %d rollback: %w", sequence, err)
			}
			if !kept {
				return fmt.Errorf("job %d lost its claim or its attempt with the worker", sequence)
			}
			if _, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=clock_timestamp() WHERE queue=$1", string(jobs)); err != nil {
				return err
			}
			if _, found, readErr := values.Get(ctx, key); readErr != nil {
				return readErr
			} else if found {
				return fmt.Errorf("uncommitted cache entry after job %d crashed", sequence)
			}
			crashes++
		}
		poll, pollErr := jobs.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, n int) error {
			if n != sequence {
				return fmt.Errorf("job %d, want %d", n, sequence)
			}
			return (cache.Store{DB: tx}).Set(ctx, key, []byte(key), 0)
		}).Poll(records)
		if pollErr != nil {
			return pollErr
		}
		ran, err := poll(ctx)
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
	testcases.Soak(t, Routes(records), []string{"/products", path, path + "/edit"}, nil,
		testcases.SoakTask{Name: "edit product", Run: productEdits(path, int64(product.LockVersion))},
		testcases.SoakTask{Name: "cache worker", Run: refresh})
	t.Logf("%d jobs, %d worker kills", sequence, crashes)
	var entries, pending, keys int
	err := db.QueryRow(t.Context(), `SELECT count(*), (SELECT count(*) FROM grail_jobs.pending),
	    (SELECT count(*) FROM grail_jobs.key_limits) FROM grail_cache.entries`).Scan(&entries, &pending, &keys)
	if err != nil || entries > 32 || pending != 0 || keys > 1 {
		t.Fatal("retained entries, jobs, limits", entries, pending, keys, err)
	}
}

// productEdits exercises the same version check and CSRF session as the edit form.
func productEdits(path string, version int64) func(context.Context, string) error {
	client := &http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	token := regexp.MustCompile(`name="authenticity_token" value="([^"]+)"`)
	return func(ctx context.Context, base string) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path+"/edit", nil)
		if err != nil {
			return err
		}
		page, err := client.Do(req)
		if err != nil {
			return err
		}
		defer func() { _ = page.Body.Close() }()
		body, err := io.ReadAll(io.LimitReader(page.Body, 1<<20))
		if err != nil {
			return err
		}
		match := token.FindSubmatch(body)
		if match == nil {
			return fmt.Errorf("missing edit token (HTTP %d)", page.StatusCode)
		}
		values := url.Values{"_method": {"PATCH"}, "version": {strconv.FormatInt(version, 10)}, "product[name]": {fmt.Sprintf("Tea %d", version)}, "product[inventory_count]": {"1"}}
		post, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, strings.NewReader(values.Encode()))
		if err != nil {
			return err
		}
		post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		post.Header.Set("X-CSRF-Token", string(match[1]))
		for _, cookie := range page.Cookies() {
			post.AddCookie(cookie)
		}
		resp, err := client.Do(post)
		if err != nil {
			return err
		}
		defer func() { _ = resp.Body.Close() }()
		if _, err = io.Copy(io.Discard, resp.Body); err != nil {
			return err
		}
		if resp.StatusCode != http.StatusSeeOther {
			return fmt.Errorf("product version %d: HTTP %d", version, resp.StatusCode)
		}
		version++
		return nil
	}
}
