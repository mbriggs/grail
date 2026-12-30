package cache_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

// The key and version each contribute one byte. Payloads grow from
// one byte to eight. b and f are leased, c aged out and h hit its TTL.
func TestCapacityVictims(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cache.Migrations())
	lite, _ := sqliteStores(t)
	run := testcases.Expect(t, 27*3*3)
	for size := range 27 {
		for _, count := range []int{0, 2, 4} {
			for _, batch := range []int{1, 3, 8} {
				name := fmt.Sprintf("bytes%d-entries%d-page%d", size, count, batch)
				run(name, func(t *testing.T) {
					ctx := t.Context()
					_, err := db.Exec(ctx, `INSERT INTO grail_cache.entries(namespace,key,value,version,created_at,expires_at,refresh_token,refresh_until)
 SELECT $1,chr(96+i)::bytea,repeat('v',i)::bytea,'1',
 CASE WHEN i IN (3,6) THEN now()-interval '2 days' ELSE now() END,
 CASE WHEN i=8 THEN now() ELSE 'infinity' END,
 CASE WHEN i IN (2,6) THEN 'busy' END,CASE WHEN i IN (2,6) THEN 'infinity'::timestamptz END
 FROM generate_series(1,8)i ORDER BY i`, name)
					check(t, err)
					_, err = lite.DB.Exec(ctx, `WITH seq(i) AS (VALUES(1),(2),(3),(4),(5),(6),(7),(8))
 INSERT INTO grail_cache_entries(namespace,key,value,version,created_at,expires_at,refresh_token,refresh_until)
 SELECT ?1,cast(char(96+i) AS blob),zeroblob(i),x'31',
 CASE WHEN i IN (3,6) THEN 0 ELSE ?2 END,
 CASE WHEN i=8 THEN 0 ELSE 9223372036854775807 END,
 CASE WHEN i IN (2,6) THEN 'busy' END,CASE WHEN i IN (2,6) THEN 9223372036854775807 END
 FROM seq ORDER BY i`, name, time.Now().UnixMicro())
					check(t, err)
					p := cache.Store{DB: pg.Wrap(db), Namespace: name}
					s := cache.Store{DB: lite.DB, Namespace: name}
					limits := cache.Limits{MaxAge: time.Hour, MaxEntries: int64(count), MaxBytes: int64(size)}
					// With both limits disabled, the age path has the same expiry order.
					keys := "abcdefgh"
					victims := capacityVictims(count, size)
					for {
						n := min(batch, len(victims))
						for _, k := range victims[:n] {
							keys = strings.ReplaceAll(keys, string(k), "")
						}
						victims = victims[n:]
						pn, err := p.Prune(ctx, limits, batch)
						check(t, err)
						sn, err := s.Prune(ctx, limits, batch)
						check(t, err)
						var pgKeys, sqliteKeys string
						check(t, db.QueryRow(ctx, "SELECT string_agg(convert_from(key,'UTF8'),'' ORDER BY id) FROM grail_cache.entries WHERE namespace=$1", name).Scan(&pgKeys))
						check(t, cachePool(t, lite).QueryRowContext(ctx, "SELECT group_concat(key,'' ORDER BY id) FROM grail_cache_entries WHERE namespace=?", name).Scan(&sqliteKeys))
						if pn != int64(n) || sn != pn || pgKeys != keys || sqliteKeys != keys {
							t.Fatalf("want %d removed leaving %q, postgres %d %q sqlite %d %q", n, keys, pn, pgKeys, sn, sqliteKeys)
						}
						if n == 0 {
							break
						}
					}
				})
			}
		}
	}
}

// Keep the longest suffix of live values that fits, newest first.
// A smaller old value cannot fill a gap left by an oversized new one.
func capacityVictims(count, size int) string {
	live := "adeg"
	used := 0
	for i := len(live) - 1; i >= 0; i-- {
		used += int(live[i]-'a') + 3
		if count > 0 && len(live)-i > count || size > 0 && used > size {
			return "ch" + live[:i+1]
		}
	}
	return "ch"
}

func TestCapacityLockedHead(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cache.Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	p := cache.Store{DB: pg.Wrap(db)}
	for _, key := range []string{"a", "b", "c", "d", "e"} {
		check(t, p.Set(ctx, key, []byte(key), 0))
	}
	_, err := db.Exec(ctx, "UPDATE grail_cache.entries SET expires_at=now() WHERE id IN (2,4)")
	check(t, err)
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	_, err = tx.Exec(ctx, "SELECT FROM grail_cache.entries WHERE id IN (1,2) FOR UPDATE")
	check(t, err)
	// d expires. a and c are excess. Only c can fill the remaining
	// slot. Even with spare batch capacity, e must stay.
	n, err := p.Prune(ctx, cache.Limits{MaxBytes: 3}, 3)
	check(t, err)
	var ids string
	check(t, db.QueryRow(ctx, "SELECT string_agg(id::text,',' ORDER BY id) FROM grail_cache.entries").Scan(&ids))
	if n != 2 || ids != "1,2,5" {
		t.Fatal(n, ids)
	}
}

// Each increment removes a few expired counters. It holds them until it commits, so it
// mustn't wait for one that another transaction has.
func TestCounterCleanupWaitsForNobody(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cache.Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := db.Exec(ctx, "INSERT INTO grail_cache.counters SELECT n::text::bytea,1,now()-interval '1 hour' FROM generate_series(1,3) n")
	check(t, err)
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	_, err = tx.Exec(ctx, "SELECT FROM grail_cache.counters WHERE key='2' FOR UPDATE")
	check(t, err)
	p := cache.Store{DB: pg.Wrap(db)}
	_, err = p.Increment(ctx, "visits", time.Hour)
	check(t, err)
	var left int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_cache.counters").Scan(&left))
	if left != 2 {
		t.Fatalf("%d counters, want the locked one and the new one", left)
	}
}
