//go:build !grail_sqlite

package job

import (
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

// Include unrelated jobs so a scan over all queues costs more than a
// queue-specific seek. Exercise the planner after prepared statements
// have lost their parameter values, as can happen on a warm worker.
func dispatchBacklog(t testing.TB) *pgxpool.Pool {
	t.Helper()
	db := testdb.Postgres(t, Migrations())
	plain := 20000
	if os.Getenv("GRAIL_PLANNER_SCALE") == "large" {
		plain = 100000
	}
	_, err := db.Exec(t.Context(), `
 INSERT INTO grail_jobs.pending(queue,payload) SELECT 'plain','1' FROM generate_series(1,$1::int)`, plain)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(t.Context(), `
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
	defer testdb.Rollback(t, tx)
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
	defer testdb.Rollback(b, tx)
	if _, err := tx.Exec(ctx, "SET LOCAL plan_cache_mode=force_generic_plan"); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		n, err := Queue[any]("idle").DispatchNext(ctx, pg.Wrap(tx), 10)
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
	defer testdb.Rollback(t, tx)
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

// Exercise the installed candidate query with the parameter values hidden
// from the planner. Even a warm worker must avoid visiting future rows
// one by one in priority order just to discover that no job is due.
func TestFuturePollPlan(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	_, err = tx.Exec(ctx, `
 SET LOCAL plan_cache_mode=force_generic_plan;
 INSERT INTO grail_jobs.pending(queue,payload,available_at)
 SELECT 'mail','1',now()+interval '1 day' FROM generate_series(1,20000);
 ANALYZE grail_jobs.pending`)
	check(t, err)
	var body string
	check(t, tx.QueryRow(ctx, `SELECT prosrc FROM pg_proc WHERE oid='grail_jobs.poll(text,text,interval,integer)'::regprocedure`).Scan(&body))
	_, body, ok := strings.Cut(body, "WHERE p.id=(")
	sql, _, end := strings.Cut(body, ")\n        RETURNING")
	if !ok || !end {
		t.Fatal("missing poll candidate query")
	}
	sql = strings.NewReplacer("=q", "=$1", "instant", "$2").Replace(sql)
	_, err = tx.Exec(ctx, "PREPARE candidate(text,timestamptz) AS "+sql)
	check(t, err)
	var plan []struct {
		Plan struct {
			Blocks int `json:"Shared Hit Blocks"`
			Reads  int `json:"Shared Read Blocks"`
		}
	}
	check(t, tx.QueryRow(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE candidate('mail',now())").Scan(&plan))
	// Allow ample room for B-tree depth, visibility checks and cold caches.
	if len(plan) != 1 || plan[0].Plan.Blocks+plan[0].Plan.Reads == 0 {
		t.Fatalf("missing buffer counts: %+v", plan)
	}
	t.Logf("candidate buffers: %+v", plan[0].Plan)
	if plan[0].Plan.Blocks+plan[0].Plan.Reads > 64 {
		t.Fatalf("future-only lookup exceeded 64 shared buffer accesses: %+v", plan)
	}
}

// A dense backlog can make PostgreSQL hash the waiter groups and sort
// them afterwards. Count live slots only for keys reached by the page.
func TestBlockedRecoveryPlan(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	_, err = tx.Exec(ctx, `
 SET LOCAL plan_cache_mode=force_generic_plan;
 INSERT INTO grail_jobs.pending(queue,payload,concurrency_key,concurrency_limit,reservation_duration)
 SELECT 'mail','1',sha256(n::text::bytea),1,interval '1 day'
 FROM generate_series(1,500) n, generate_series(1,10);
 -- The first three keys hold live reservations. The next two can transfer.
 UPDATE grail_jobs.pending SET reserved_until=now() WHERE slot IS NOT NULL
   AND concurrency_key NOT IN (SELECT digest FROM grail_jobs.key_limits ORDER BY digest LIMIT 3);
 ANALYZE grail_jobs.pending;
 ANALYZE grail_jobs.key_limits;`)
	check(t, err)
	_, err = tx.Exec(ctx, "PREPARE recovery(integer) AS "+releasePage)
	check(t, err)
	type node struct {
		Alias string
		Plans []node
		Loops int     `json:"Actual Loops"`
		Rows  float64 `json:"Actual Rows"`
	}
	var plan []struct{ Plan node }
	check(t, tx.QueryRow(ctx, "EXPLAIN (ANALYZE, TIMING OFF, FORMAT JSON) EXECUTE recovery(2)").Scan(&plan))
	if len(plan) != 1 || plan[0].Plan.Rows != 2 {
		t.Fatalf("expected two promotions: %+v", plan)
	}
	probes, attempts := 0, 0
	for pending := []node{plan[0].Plan}; len(pending) > 0; {
		n := pending[0]
		pending = append(pending[1:], n.Plans...)
		switch n.Alias {
		case "h":
			probes += n.Loops
		case "r":
			attempts += n.Loops
		}
	}
	if probes != 5 || attempts != 2 {
		t.Fatalf("got %d holder checks and %d release attempts, want 5 and 2: %+v", probes, attempts, plan)
	}
}
