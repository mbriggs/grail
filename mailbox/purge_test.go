package mailbox

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestPurgeBatchContention(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	db := database(t)
	cutoff := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	// An operator is retrying the oldest receipt. Keep that transaction open
	// while two cleanup sessions take disjoint pages from the same backlog.
	id := exhausted(t, db)
	_, err := db.Exec(ctx, `INSERT INTO grail_mailbox.inbound_emails(digest,source,status,processed_at)
 SELECT n::text::bytea,'mail','bounced',$1::timestamptz - n * interval '1 microsecond'
 FROM generate_series(0,4) n`, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	operator, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer operator.Rollback(context.Background())
	if ok, err := Retry(ctx, operator, id); err != nil || !ok {
		t.Fatal(ok, err)
	}
	first, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Rollback(context.Background())
	if n, err := PurgeBatch(ctx, first, cutoff, 2); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if n, err := PurgeBatch(ctx, db, cutoff, 10); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if err := operator.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := first.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var left string
	if err := db.QueryRow(ctx, `SELECT string_agg(convert_from(digest,'UTF8'),',' ORDER BY digest)
 FROM grail_mailbox.inbound_emails WHERE status='bounced'`).Scan(&left); err != nil || left != "0,3,4" {
		t.Fatal(left, err)
	}
	if n, err := PurgeBatch(ctx, db, cutoff, 10); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	var pending, atCutoff, jobs int
	err = db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE id=$1 AND status='pending'),
 count(*) FILTER (WHERE processed_at=$2),(SELECT count(*) FROM grail_jobs.pending)
 FROM grail_mailbox.inbound_emails`, id, cutoff).Scan(&pending, &atCutoff, &jobs)
	if err != nil || pending != 1 || atCutoff != 1 || jobs != 1 {
		t.Fatal(pending, atCutoff, jobs, err)
	}
	if n, err := PurgeBatch(ctx, db, cutoff.Add(time.Microsecond), 0); err == nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := PurgeBatch(ctx, db, cutoff.Add(time.Microsecond), 1); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestPurgeBatchPlan(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	tx, err := database(t).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	_, err = tx.Exec(ctx, `INSERT INTO grail_mailbox.inbound_emails(digest,source,status,processed_at)
 SELECT n::text::bytea,'mail','delivered',statement_timestamp()-interval '31 days'
 FROM generate_series(1,20000)n;
 ANALYZE grail_mailbox.inbound_emails;
 SET LOCAL plan_cache_mode=force_generic_plan;
 PREPARE sweep(timestamptz,bigint) AS `+purgeBatchSQL)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := tx.Query(ctx, "EXPLAIN (ANALYZE,TIMING OFF,COSTS OFF) EXECUTE sweep(now(),500)")
	if err != nil {
		t.Fatal(err)
	}
	lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	plan := strings.Join(lines, "\n")
	if !strings.Contains(plan, "inbound_processed") || !strings.Contains(plan, "inbound_emails_pkey") || strings.Contains(plan, "Seq Scan") || strings.Contains(plan, "Sort") {
		t.Fatal(plan)
	}
	t.Log(plan)
}
