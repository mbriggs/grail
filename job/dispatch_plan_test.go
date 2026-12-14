package job

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"grail/internal/testcases"
	"grail/internal/testdb"
)

// Include unrelated jobs so a scan over all queues costs more than a
// queue-specific seek. Exercise the planner after prepared statements
// have lost their parameter values, as can happen on a warm worker.
func dispatchBacklog(t testing.TB) *pgxpool.Pool {
	t.Helper()
	db := testdb.Postgres(t, Migrations())
	_, err := db.Exec(t.Context(), `
 INSERT INTO grail_jobs.pending(queue,payload) SELECT 'plain','1' FROM generate_series(1,20000);
 INSERT INTO grail_jobs.pending(queue,payload,concurrency_key,concurrency_limit,reservation_duration,available_at)
 SELECT 'q'||(n%10),'1',sha256(n::text::bytea),1,interval '1 day',now()+interval '1 day' FROM generate_series(1,2000) n;
 UPDATE grail_jobs.pending SET available_at=now() WHERE concurrency_key IS NOT NULL;
 ANALYZE grail_jobs.pending;
 ANALYZE grail_jobs.key_limits;`)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func TestDispatchPlans(t *testing.T) {
	t.Parallel()
	runCase := testcases.Expect(t, 2)
	db := dispatchBacklog(t)
	ctx := t.Context()
	tx, err := db.Begin(ctx)
	check(t, err)
	defer tx.Rollback(context.Background())
	_, err = tx.Exec(ctx, "SET LOCAL plan_cache_mode=force_generic_plan")
	check(t, err)
	// EXPLAIN of a PL/pgSQL call hides its nested query. Read the actual
	// locking SELECT from the installed function, never a test-owned copy.
	var body string
	check(t, tx.QueryRow(ctx, `SELECT prosrc FROM pg_proc WHERE oid='grail_jobs.dispatch_page(text,integer)'::regprocedure`).Scan(&body))
	pages := strings.Split(body, "RETURN QUERY")
	if len(pages) != 3 {
		t.Fatal("expected global and queue locking statements")
	}
	for i, tc := range []struct{ name, queue, index string }{{"global", "NULL", "pending_global_dispatch"}, {"single", "'q1'", "pending_dispatch"}} {
		runCase(tc.name, func(t *testing.T) {
			sql, _, ok := strings.Cut(pages[i+1], ";")
			if !ok {
				t.Fatal("missing query terminator")
			}
			_, err := tx.Exec(ctx, "PREPARE "+tc.name+"(text,integer) AS "+sql)
			check(t, err)
			rows, err := tx.Query(ctx, "EXPLAIN (COSTS OFF) EXECUTE "+tc.name+"("+tc.queue+",10)")
			check(t, err)
			lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
			check(t, err)
			plan := strings.Join(lines, "\n")
			if !strings.Contains(plan, "using "+tc.index+" ") {
				t.Errorf("expected %s:\n%s", tc.index, plan)
			}
		})
	}
}

func BenchmarkIdleDispatch(b *testing.B) {
	db := dispatchBacklog(b)
	ctx := b.Context()
	tx, err := db.Begin(ctx)
	if err != nil {
		b.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(ctx, "SET LOCAL plan_cache_mode=force_generic_plan"); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		n, err := Admin("idle").DispatchNext(ctx, tx, 10)
		if err != nil || n != 0 {
			b.Fatal(n, err)
		}
	}
}

func TestExpiryPlan(t *testing.T) {
	t.Parallel()
	db := dispatchBacklog(t)
	ctx := t.Context()
	tx, err := db.Begin(ctx)
	check(t, err)
	defer tx.Rollback(context.Background())
	_, err = tx.Exec(ctx, `
 SET LOCAL plan_cache_mode=force_generic_plan;
 INSERT INTO grail_jobs.pending(queue,payload,concurrency_key,concurrency_limit,reservation_duration)
 SELECT 'wait'||(n%100),'1',sha256(('other'||(n%100))::bytea),1,interval '1 day' FROM generate_series(1,2000) n;
 UPDATE grail_jobs.pending SET reserved_until=now() WHERE slot IS NOT NULL;
 ANALYZE grail_jobs.pending;`)
	check(t, err)
	var body string
	check(t, tx.QueryRow(ctx, `SELECT prosrc FROM pg_proc WHERE oid='grail_jobs.dispatch_batch(text,integer)'::regprocedure`).Scan(&body))
	_, sql, ok := strings.Cut(body, "FOR promotion IN")
	if !ok {
		t.Fatal("missing recovery query")
	}
	sql, _, _ = strings.Cut(sql, "LOOP")
	_, err = tx.Exec(ctx, "PREPARE expiry(text,integer) AS "+sql)
	check(t, err)
	rows, err := tx.Query(ctx, "EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF) EXECUTE expiry('idle',10)")
	check(t, err)
	lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
	check(t, err)
	plan := strings.Join(lines, "\n")
	if !strings.Contains(plan, "pending_expiry") || !strings.Contains(plan, "pending_blocked") || !strings.Contains(plan, "Index Cond: (queue = $1") {
		t.Errorf("expected indexed expiry and queue probes:\n%s", plan)
	}
}
