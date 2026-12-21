package mailbox

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func TestPurgeBatchContention(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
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
	defer testdb.Rollback(t, operator)
	if ok, retryErr := Retry(ctx, pg.Wrap(operator), id); retryErr != nil || !ok {
		t.Fatal(ok, retryErr)
	}
	first, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testdb.Rollback(t, first)
	if n, purgeBatchErr := PurgeBatch(ctx, pg.Wrap(first), cutoff, 2); purgeBatchErr != nil || n != 2 {
		t.Fatal(n, purgeBatchErr)
	}
	if n, purgeBatchErr := PurgeBatch(ctx, pg.Wrap(db), cutoff, 10); purgeBatchErr != nil || n != 2 {
		t.Fatal(n, purgeBatchErr)
	}
	if commitErr := operator.Commit(ctx); commitErr != nil {
		t.Fatal(commitErr)
	}
	if rollbackErr := first.Rollback(ctx); rollbackErr != nil {
		t.Fatal(rollbackErr)
	}
	var left string
	if scanErr := db.QueryRow(ctx, `SELECT string_agg(convert_from(digest,'UTF8'),',' ORDER BY digest)
 FROM grail_mailbox.inbound_emails WHERE status='bounced'`).Scan(&left); scanErr != nil || left != "0,3,4" {
		t.Fatal(left, scanErr)
	}
	if n, purgeBatchErr := PurgeBatch(ctx, pg.Wrap(db), cutoff, 10); purgeBatchErr != nil || n != 2 {
		t.Fatal(n, purgeBatchErr)
	}
	var pending, atCutoff, jobs int
	err = db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE id=$1 AND status='pending'),
 count(*) FILTER (WHERE processed_at=$2),(SELECT count(*) FROM grail_jobs.pending)
 FROM grail_mailbox.inbound_emails`, id, cutoff).Scan(&pending, &atCutoff, &jobs)
	if err != nil || pending != 1 || atCutoff != 1 || jobs != 1 {
		t.Fatal(pending, atCutoff, jobs, err)
	}
	if n, err := PurgeBatch(ctx, pg.Wrap(db), cutoff.Add(time.Microsecond), 0); err == nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := PurgeBatch(ctx, pg.Wrap(db), cutoff.Add(time.Microsecond), 1); err != nil || n != 1 {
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
	defer testdb.Rollback(t, tx)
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

func TestSweepResume(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cutoff := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	// ID order reverses at the timestamp boundary. A late arrival behind
	// the cursor is eligible only when the next sweep starts.
	exec(`INSERT INTO grail_mailbox.inbound_emails(digest,source,status,processed_at)
 SELECT pos::text::bytea,'mail','bounced',$1::timestamptz-n*interval '1 microsecond'
 FROM unnest(ARRAY[0,1,1,2,2]) WITH ORDINALITY AS input(n,pos)`, cutoff)
	s := Sweep{Before: cutoff}
	page := func(limit int, want int64) {
		t.Helper()
		n, err := s.Next(ctx, pg.Wrap(db), limit)
		if err != nil || n != want {
			t.Fatalf("deleted %d want %d: %v", n, want, err)
		}
	}
	if _, err := s.Next(ctx, pg.Wrap(db), 0); err == nil {
		t.Fatal("zero limit")
	}
	page(1, 1)
	exec(`INSERT INTO grail_mailbox.inbound_emails(digest,source,status,processed_at)
 VALUES ('late','mail','failed',$1::timestamptz-interval '3 microseconds')`, cutoff)
	exec(`CREATE FUNCTION stop_page() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'blocked'; END $$;
 CREATE TRIGGER retry_page AFTER DELETE ON grail_mailbox.inbound_emails
 FOR EACH ROW EXECUTE FUNCTION stop_page()`)
	if _, err := s.Next(ctx, pg.Wrap(db), 2); err == nil {
		t.Fatal("lost page error")
	}
	exec("DROP TRIGGER retry_page ON grail_mailbox.inbound_emails")
	page(2, 2)
	page(2, 1)
	page(2, 0)
	s = Sweep{Before: cutoff}
	page(2, 1)
	s = Sweep{Before: cutoff.Add(time.Microsecond)}
	page(2, 1)
}
