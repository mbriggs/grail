package cache_test

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func TestCacheLifetime(t *testing.T) {
	t.Parallel()
	runCase := testcases.Expect(t, 2)
	runCase("postgres", func(t *testing.T) {
		ctx := t.Context()
		db := testdb.Postgres(t, cache.Migrations())
		store := cache.Store{DB: pg.Wrap(db)}
		check(t, store.Set(ctx, "long", []byte("live"), 0))
		_, err := db.Exec(ctx, "UPDATE grail_cache.entries SET expires_at='9999-01-01',created_at='1500-01-01'")
		check(t, err)
		if v, ok, getErr := store.Local().Get(ctx, "long"); getErr != nil || !ok || string(v) != "live" {
			t.Errorf("far expiry %q %v %v", v, ok, getErr)
		}
		stats, err := store.Stats(ctx)
		check(t, err)
		if age := stats["default"].OldestAge; age == nil || *age != math.MaxInt64 {
			t.Errorf("age %v", age)
		}
		exerciseFIFO(t, store, func() {
			_, err := db.Exec(ctx, "UPDATE grail_cache.entries SET created_at=statement_timestamp()-interval '1 day'")
			check(t, err)
		})
	})
	runCase("sqlite", func(t *testing.T) {
		ctx := t.Context()
		store, _ := sqliteStores(t)
		exerciseFIFO(t, store, func() {
			_, err := store.DB.Exec(ctx, "UPDATE grail_cache_entries SET created_at=0")
			check(t, err)
		})
	})
}

func exerciseFIFO(t *testing.T, store interface {
	Set(context.Context, string, []byte, time.Duration) error
	Fetch(context.Context, string, cache.FetchOptions, func(context.Context) ([]byte, error)) ([]byte, error)
	Prune(context.Context, cache.Limits, int) (int64, error)
	Get(context.Context, string) ([]byte, bool, error)
}, age func()) {
	ctx := t.Context()
	_, err := store.Prune(ctx, cache.Limits{MaxAge: time.Hour}, 10)
	check(t, err)
	for _, k := range []string{"set", "fetch"} {
		check(t, store.Set(ctx, k, nil, 0))
	}
	age()
	check(t, store.Set(ctx, "new", nil, 0))
	check(t, store.Set(ctx, "set", []byte("fresh"), time.Hour))
	_, err = store.Fetch(ctx, "fetch", cache.FetchOptions{Force: true, TTL: time.Hour}, func(context.Context) ([]byte, error) { return []byte("fresh"), nil })
	check(t, err)
	for _, k := range []string{"set", "fetch"} {
		if v, ok, err := store.Get(ctx, k); err != nil || !ok || string(v) != "fresh" {
			t.Fatal(k, v, ok, err)
		}
	}
	if n, err := store.Prune(ctx, cache.Limits{MaxAge: time.Hour}, 10); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if _, ok, err := store.Get(ctx, "new"); err != nil || !ok {
		t.Fatal(ok, err)
	}
}

// Each bit selects one condition independently. A nonbinding capacity
// limit exercises the original ranking query against the same histories.
func TestAgePruneHistories(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	pool := testdb.Postgres(t, cache.Migrations())
	lite, _ := sqliteStores(t)
	for _, capacity := range []int64{0, 100} {
		for _, batch := range []int{1, 2, 3, 4} {
			ns := fmt.Sprintf("age-%d-%d", capacity, batch)
			p := cache.Store{DB: pg.Wrap(pool), Namespace: ns}
			s := cache.Store{DB: lite.DB, Namespace: ns}
			// Mix protected and unprotected rows. Age order differs from
			// insertion order, and one expired entry meets both cutoffs.
			order := []byte{7, 0, 2, 5, 1, 4, 3, 6}
			for _, mask := range order {
				old, expired, leased := mask&1 != 0, mask&2 != 0, mask&4 != 0
				_, err := pool.Exec(ctx, `INSERT INTO grail_cache.entries(namespace,key,value,created_at,expires_at,refresh_token,refresh_until)
 VALUES ($1,$2,'v',CASE WHEN $3 THEN now()-interval '2 days' ELSE now() END,
 CASE WHEN $4 THEN now()-interval '1 day' ELSE 'infinity' END,
 CASE WHEN $5 THEN 'lease' END,CASE WHEN $5 THEN now()+interval '1 day' END)`, ns, []byte{mask}, old, expired, leased)
				check(t, err)
				_, err = s.DB.Exec(ctx, `INSERT INTO grail_cache_entries(namespace,key,value,created_at,expires_at,refresh_token,refresh_until)
 VALUES (?1,?2,x'01',CASE WHEN ?3 THEN 0 ELSE ?6 END,CASE WHEN ?4 THEN 0 ELSE 9223372036854775807 END,
 CASE WHEN ?5 THEN 'lease' END,CASE WHEN ?5 THEN 9223372036854775807 END)`, ns, []byte{mask}, old, expired, leased, time.Now().UnixMicro())
				check(t, err)
			}
			limits := cache.Limits{MaxAge: time.Hour, MaxEntries: capacity}
			// FIFO victims are TTL-only (2), age-only (1), then both (3).
			survivors := [][]byte{
				{7, 0, 2, 5, 1, 4, 3, 6},
				{7, 0, 5, 1, 4, 3, 6},
				{7, 0, 5, 4, 3, 6},
				{7, 0, 5, 4, 6},
			}
			for removed := 0; ; {
				n, err := p.Prune(ctx, limits, batch)
				check(t, err)
				m, err := s.Prune(ctx, limits, batch)
				check(t, err)
				if n != int64(min(batch, 3-removed)) || m != n {
					t.Fatal(ns, n, m, removed)
				}
				removed += int(n)
				want := survivors[removed]
				var a, b []byte
				check(t, pool.QueryRow(ctx, "SELECT string_agg(key,''::bytea ORDER BY id) FROM grail_cache.entries WHERE namespace=$1", ns).Scan(&a))
				check(t, cachePool(t, s).QueryRowContext(ctx, "SELECT CAST(group_concat(key,'') AS BLOB) FROM (SELECT key FROM grail_cache_entries WHERE namespace=? ORDER BY id)", ns).Scan(&b))
				if !bytes.Equal(a, want) || !bytes.Equal(b, want) {
					t.Fatalf("%s survivors pg=%v sqlite=%v want=%v", ns, a, b, want)
				}
				if n == 0 {
					break
				}
			}
		}
	}
}

// Solid Cache samples from the first three batches of IDs. Make the
// first sweep deterministic and leave one old entry outside that prefix.
func TestSolidCacheAgeExpiry(t *testing.T) {
	t.Parallel()
	solid := testcases.Reference(t, "GRAIL_SOLID_CACHE_ROOT")
	rails := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	db := testdb.Postgres(t, cache.Migrations())
	ctx := t.Context()
	_, err := db.Exec(ctx, `INSERT INTO grail_cache.entries(namespace,key,value,created_at,expires_at)
 SELECT 'labels',n::text::bytea,'v',CASE WHEN n IN (1,2,7) THEN now()-interval '2 hours' ELSE now() END,'infinity'
 FROM generate_series(1,7)n ORDER BY n`)
	check(t, err)
	cmd := testcases.Ruby(ctx, "-I"+filepath.Join(solid, "app/models"), "-I"+filepath.Join(solid, "lib"),
		"-I"+filepath.Join(rails, "activesupport/lib"), "-I"+filepath.Join(rails, "activemodel/lib"),
		"-I"+filepath.Join(rails, "activerecord/lib"), "testdata/expiry.rb")
	cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+db.Config().ConnString())
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "3,4,5,6,7\n3,4,5,6,7\n16,4\n8,8\n0,12" {
		t.Fatalf("Solid Cache expiry: %v %s", err, out)
	}
	store := cache.Store{DB: pg.Wrap(db), Namespace: "labels"}
	for _, batch := range []int{2, 1} {
		n, err := store.Prune(ctx, cache.Limits{MaxAge: time.Hour}, batch)
		if err != nil || n != int64(batch) {
			t.Fatal(n, err)
		}
		var ids string
		check(t, db.QueryRow(ctx, "SELECT string_agg(id::text,',' ORDER BY id) FROM grail_cache.entries").Scan(&ids))
		if (batch == 2 && ids != "3,4,5,6,7") || (batch == 1 && ids != "3,4,5,6") {
			t.Fatal(batch, ids)
		}
	}
}
