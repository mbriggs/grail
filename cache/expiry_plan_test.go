package cache

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
	_ "modernc.org/sqlite"
)

func freshPostgres(t testing.TB) *pgxpool.Pool {
	t.Helper()
	db := testdb.Postgres(t, Migrations())
	_, err := db.Exec(t.Context(), `INSERT INTO grail_cache.entries(namespace,key,value,expires_at)
 SELECT 'labels',n::text::bytea,'value','infinity' FROM generate_series(1,20000)n;
 ANALYZE grail_cache.entries`)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func freshSQLite(t testing.TB) SQLite {
	t.Helper()
	path := filepath.Join(t.TempDir(), "labels.db")
	r := migrate.Runner{SQLitePath: path, Sources: []fs.FS{SQLiteMigrations()}}
	if err := r.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	_, err = db.ExecContext(t.Context(), `WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<20000)
 INSERT INTO grail_cache_entries(namespace,key,value,created_at,expires_at)
 SELECT 'labels',CAST(n AS BLOB),x'01',?1,9223372036854775807 FROM seq`, time.Now().UnixMicro())
	if err != nil {
		t.Fatal(err)
	}
	return SQLite{DB: db, Namespace: "labels"}
}

// A periodic maintenance pass through a warm cache should have little work.
func BenchmarkPruneFresh(b *testing.B) {
	run := func(b *testing.B, prune func(context.Context, Limits, int) (int64, error)) {
		for _, tc := range []struct {
			name   string
			limits Limits
		}{
			{"age", Limits{MaxAge: time.Hour}},
			{"entries", Limits{MaxEntries: 20000}},
			{"bytes", Limits{MaxBytes: 1 << 20}},
		} {
			b.Run(tc.name, func(b *testing.B) {
				limits := tc.limits
				ctx := b.Context()
				b.ReportAllocs()
				for b.Loop() {
					n, err := prune(ctx, limits, 100)
					if n != 0 || err != nil {
						b.Fatal(n, err)
					}
				}
			})
		}
	}
	b.Run("postgres", func(b *testing.B) { run(b, Postgres{DB: freshPostgres(b), Namespace: "labels"}.Prune) })
	b.Run("sqlite", func(b *testing.B) { run(b, freshSQLite(b).Prune) })
}

func TestPruneAgePlans(t *testing.T) {
	ctx := t.Context()
	p := freshPostgres(t)
	tx, err := p.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	_, err = tx.Exec(ctx, "SET LOCAL plan_cache_mode=force_generic_plan; PREPARE age(text,integer,interval) AS "+pruneAge)
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []struct {
		name, setup string
		survivors   int
	}{
		{"fresh", "", 20000},
		{"tail", "UPDATE grail_cache.entries SET expires_at=now() WHERE id=20000", 19999},
		{"leased", "UPDATE grail_cache.entries SET expires_at=now(),refresh_token='busy',refresh_until=now()+interval '1 hour' WHERE id=1", 19999},
		{"age", "UPDATE grail_cache.entries SET created_at=now()-interval '2 hours' WHERE id=19998", 19998},
	} {
		if scenario.setup != "" {
			tag, err := tx.Exec(ctx, scenario.setup)
			if err != nil || tag.RowsAffected() != 1 {
				t.Fatal(tag, err)
			}
		}
		var plan []struct {
			Plan struct {
				Hits  int `json:"Shared Hit Blocks"`
				Reads int `json:"Shared Read Blocks"`
			}
		}
		err := tx.QueryRow(ctx, "EXPLAIN (ANALYZE, BUFFERS, TIMING OFF, FORMAT JSON) EXECUTE age('labels',100,'1 hour')").Scan(&plan)
		if err != nil || len(plan) != 1 {
			t.Fatal(plan, err)
		}
		// Include the DELETE itself. A hash join can scan the table a
		// second time even if candidate selection uses the right indexes.
		blocks := plan[0].Plan.Hits + plan[0].Plan.Reads
		t.Logf("%s: %d shared blocks", scenario.name, blocks)
		if blocks == 0 || blocks > 100 {
			t.Errorf("%s: expected indexed expiry, touched %d blocks", scenario.name, blocks)
		}
		var n int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM grail_cache.entries").Scan(&n); err != nil || n != scenario.survivors {
			t.Fatal(scenario.name, n, err)
		}
	}
}

func TestPruneAgeOverflow(t *testing.T) {
	ctx := t.Context()
	p := freshPostgres(t)
	// Fill the TTL probe before it reaches the oldest (age-only)
	// candidates. One is locked, one is leased, and the third must win.
	_, err := p.Exec(ctx, `UPDATE grail_cache.entries SET expires_at=now() WHERE id>10000;
 UPDATE grail_cache.entries SET created_at=now()-interval '2 hours' WHERE id<=3;
 UPDATE grail_cache.entries SET refresh_token='busy', refresh_until=now()+interval '1 hour' WHERE id=2`)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := p.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(ctx, "SELECT id FROM grail_cache.entries WHERE id=1 FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	store := Postgres{DB: p, Namespace: "labels"}
	if n, err := store.Prune(ctx, Limits{MaxAge: time.Hour}, 1); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	var exists bool
	if err := p.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM grail_cache.entries WHERE id=3)").Scan(&exists); err != nil || exists {
		t.Fatal("skipped oldest eligible entry", err)
	}
}

func TestSQLitePruneAgePlan(t *testing.T) {
	ctx := t.Context()
	var lines []string
	s := freshSQLite(t)
	plan, err := s.DB.QueryContext(ctx, "EXPLAIN QUERY PLAN "+sqlitePruneAge, s.Namespace, sqliteNow{}, time.Hour.Microseconds(), 100)
	if err != nil {
		t.Fatal(err)
	}
	defer plan.Close()
	for plan.Next() {
		var line string
		var n int
		if err := plan.Scan(&n, &n, &n, &line); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, line)
	}
	if err := plan.Err(); err != nil {
		t.Fatal(err)
	}
	lite := strings.Join(lines, "\n")
	if !strings.Contains(lite, "grail_cache_age") || !strings.Contains(lite, "grail_cache_expiry") || strings.Contains(lite, "SCAN grail_cache_entries") {
		t.Fatalf("expected indexed age and TTL checks:\n%s", lite)
	}
}

// Use a fixed iteration count so both engines start each sweep at the
// same occupancy. A concurrent writer continually replaces the newest key.
func BenchmarkPruneWriting(b *testing.B) {
	for _, tc := range []struct {
		name  string
		limit int64
	}{
		{"within", 1 << 22}, {"over", 1 << 15},
	} {
		b.Run("postgres/"+tc.name, func(b *testing.B) {
			db := freshPostgres(b)
			_, err := db.Exec(b.Context(), `UPDATE grail_cache.entries SET value=repeat('x', (id%257)::int)::bytea,
 expires_at=CASE WHEN id=19998 THEN now() ELSE 'infinity' END,
 refresh_token=CASE WHEN id%101=1 THEN 'busy' END,
 refresh_until=CASE WHEN id%101=1 THEN 'infinity'::timestamptz END`)
			if err != nil {
				b.Fatal(err)
			}
			benchmarkWriter(b, Postgres{DB: db, Namespace: "labels"}, tc.limit)
		})
		b.Run("sqlite/"+tc.name, func(b *testing.B) {
			store := freshSQLite(b)
			_, err := store.DB.ExecContext(b.Context(), `UPDATE grail_cache_entries SET value=zeroblob(id%257),
 expires_at=CASE WHEN id=19998 THEN 0 ELSE 9223372036854775807 END,
 refresh_token=CASE WHEN id%101=1 THEN 'busy' END,
 refresh_until=CASE WHEN id%101=1 THEN 9223372036854775807 END`)
			if err != nil {
				b.Fatal(err)
			}
			benchmarkWriter(b, store, tc.limit)
		})
	}
}

func benchmarkWriter(b *testing.B, store interface {
	Set(context.Context, string, []byte, time.Duration) error
	Prune(context.Context, Limits, int) (int64, error)
}, limit int64) {
	ctx := b.Context()
	stop := make(chan struct{})
	done := make(chan error, 1)
	ready := make(chan struct{})
	var delays []time.Duration
	go func() {
		for {
			start := time.Now()
			err := store.Set(ctx, "printer", []byte("tea"), 0)
			delays = append(delays, time.Since(start))
			if len(delays) == 1 {
				close(ready)
			}
			if err != nil {
				done <- err
				return
			}
			select {
			case <-stop:
				done <- nil
				return
			default:
			}
		}
	}()
	<-ready
	defer func() {
		close(stop)
		if err := <-done; err != nil {
			b.Fatal(err)
		}
		slices.Sort(delays)
		b.ReportMetric(float64(delays[len(delays)*99/100].Microseconds()), "writer-p99-us")
		b.ReportMetric(float64(delays[len(delays)-1].Microseconds()), "writer-max-us")
		b.ReportMetric(float64(len(delays))/float64(b.N), "writes/op")
	}()
	i := 0
	for b.Loop() {
		n, err := store.Prune(ctx, Limits{MaxBytes: limit}, 10)
		want := int64(0)
		if limit == 1<<15 {
			want = 10
		} else if i == 0 {
			want = 1
		}
		if err != nil || (i < 40 && n != want) || n > 10 {
			b.Fatal(i, n, err)
		}
		i++
	}
}
