package cache

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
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
	db, err := sql.Open("sqlite", path)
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
		ctx := b.Context()
		b.ReportAllocs()
		for b.Loop() {
			n, err := prune(ctx, Limits{MaxAge: time.Hour}, 100)
			if n != 0 || err != nil {
				b.Fatal(n, err)
			}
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
	rows, err := tx.Query(ctx, "EXPLAIN (ANALYZE, TIMING OFF,COSTS OFF) EXECUTE age('labels',100,'1 hour')")
	if err != nil {
		t.Fatal(err)
	}
	lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	pg := strings.Join(lines, "\n")
	if !strings.Contains(pg, "entries_age") || !strings.Contains(pg, "entries_expiration") || strings.Contains(pg, "Rows Removed by Filter: 20000") || strings.Contains(pg, "WindowAgg") {
		t.Fatalf("expected indexed age and TTL checks on a warm namespace:\n%s", pg)
	}
	lines = nil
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
