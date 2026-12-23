package job

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

// A volatile function lets us place complete claim/park/retry cycles between
// the caller's statement snapshot and the UPDATE that acquires the lease.
// Each manual retry restores attempts=0. Only the last checkpoint is valid.
func TestClaimHistories(t *testing.T) {
	t.Parallel()
	runCase := testcases.Expect(t, 4)
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	_, err := db.Exec(ctx, `
 CREATE FUNCTION replay_before_claim(token text, cycles int)
 RETURNS TABLE(job_id bigint,attempt integer,body jsonb,counts jsonb)
 LANGUAGE plpgsql AS $$
 BEGIN
   FOR i IN 1..cycles LOOP
     PERFORM * FROM grail_jobs.poll('history','prior',interval '1 minute',10);
     UPDATE grail_jobs.pending SET claim_token=NULL,failed_at=clock_timestamp(),
       continuation=jsonb_build_object('page',i),priority=-i,
       environment=jsonb_build_object('locale','revision-'||i)
       WHERE claim_token='prior';
     UPDATE grail_jobs.pending SET attempts=0,failed_at=NULL,available_at=clock_timestamp()
       WHERE failed_at IS NOT NULL;
   END LOOP;
   RETURN QUERY SELECT * FROM grail_jobs.poll('history',token,interval '1 minute',10);
 END $$`)
	check(t, err)
	for cycles := 0; cycles <= 3; cycles++ {
		runCase(fmt.Sprint(cycles), func(t *testing.T) {
			tx, err := db.Begin(ctx)
			check(t, err)
			defer testdb.RollbackContext(ctx, t, tx)
			_, err = tx.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload,environment)
 VALUES('history','7','{"locale":"revision-0"}')`)
			check(t, err)
			c := claim{token: "fresh"}
			check(t, c.poll(ctx, pg.WrapTx(tx), "replay_before_claim($1,$2)", []any{c.token, cycles}))
			var p struct{ Page int }
			var env Environment
			check(t, json.Unmarshal(c.progress, &p))
			check(t, json.Unmarshal(c.environment, &env))
			if c.attempt != 1 || p.Page != cycles || int(c.priority) != -cycles || env.Locale != fmt.Sprintf("revision-%d", cycles) {
				t.Fatalf("attempt=%d page=%d priority=%d locale=%s", c.attempt, p.Page, c.priority, env.Locale)
			}
		})
	}
}

// Simulate a poll returning a row whose ownership cannot be verified.
// Even when no observer is installed the failed read must undo the claim.
func TestExternalClaimReadFailure(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	_, err := db.Exec(ctx, `
 INSERT INTO grail_jobs.pending(queue,payload) VALUES('history','7');
 ALTER FUNCTION grail_jobs.poll(text,text,interval,integer) RENAME TO real_poll;
 CREATE FUNCTION grail_jobs.poll(q text,token text,lease interval,batch_size integer)
 RETURNS TABLE(job_id bigint,attempt integer,body jsonb,counts jsonb)
 LANGUAGE plpgsql AS $$
 BEGIN
   RETURN QUERY SELECT * FROM grail_jobs.real_poll(q,'wrong',lease,batch_size);
 END $$`)
	check(t, err)
	worked, err := pollOne(ctx, db, Queue[int]("history").Handle(func(context.Context, int64, int) error {
		t.Error("unverified handler ran")
		return nil
	}))
	var ready bool
	check(t, db.QueryRow(ctx, `SELECT attempts=0 AND claim_token IS NULL AND available_at<=clock_timestamp()
 FROM grail_jobs.pending`).Scan(&ready))
	if worked || !errors.Is(err, ErrClaimLost) || !ready {
		t.Fatalf("worked=%t err=%v ready=%t", worked, err, ready)
	}
}

// Exhaust all three-transition histories. The model tracks only externally
// visible counters and the last completed page. Expiration changes ownership
// only when another worker claims the job.
func TestLeaseHistories(t *testing.T) {
	t.Parallel()
	runCase := testcases.Expect(t, 4*4*4)
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	for _, a := range "PYRE" {
		for _, b := range "PYRE" {
			for _, d := range "PYRE" {
				trace := string([]rune{a, b, d})
				runCase(trace, func(t *testing.T) {
					tx, err := db.Begin(ctx)
					check(t, err)
					defer testdb.RollbackContext(ctx, t, tx)
					checkLeaseHistory(t, ctx, tx, trace)
				})
			}
		}
	}
}

func checkLeaseHistory(t *testing.T, ctx context.Context, tx pgx.Tx, trace string) {
	const queue = "history"
	check(t, Queue[int](queue).Enqueue(ctx, pg.WrapTx(tx), 7))
	current, err := takeTx(ctx, pg.WrapTx(tx), queue, 0)
	check(t, err)
	attempt, page, resumes := 1, 0, 0
	var past []claim
	for _, step := range trace {
		past = append(past, current)
		switch step {
		case 'P': // park and manually retry
			check(t, current.apply(ctx, pg.WrapTx(tx), resolution{action: park, cause: errors.New("park")}))
			var id FailureID
			check(t, tx.QueryRow(ctx, "SELECT failure_id FROM grail_jobs.pending").Scan(&id.ID))
			n, retryErr := Queue[any](queue).Retry(ctx, pg.WrapTx(tx), id)
			check(t, retryErr)
			if n != 1 {
				t.Fatal("retry missed failure")
			}
			attempt, resumes = 0, 0
		case 'Y': // yield after a page
			page++
			resumes++
			check(t, current.apply(ctx, pg.WrapTx(tx), resolution{progress: []byte(fmt.Sprintf(`{"page":%d}`, page))}))
		case 'R': // automatic retry
			check(t, current.apply(ctx, pg.WrapTx(tx), resolution{action: reschedule, cause: errors.New("retry")}))
		case 'E': // worker disappeared
			_, err = tx.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=clock_timestamp()")
			check(t, err)
		}
		attempt++
		current, err = takeTx(ctx, pg.WrapTx(tx), queue, 0)
		check(t, err)
		var p struct{ Page int }
		check(t, json.Unmarshal(current.progress, &p))
		if current.id != past[0].id || current.attempt != attempt || p.Page != page || current.counts[""] != resumes {
			t.Fatalf("after %c: got attempt/page/resumes %d/%d/%d want %d/%d/%d", step, current.attempt, p.Page, current.counts[""], attempt, page, resumes)
		}
		for _, old := range past {
			if err := old.apply(ctx, pg.WrapTx(tx), resolution{progress: []byte(`{"page":999}`)}); !errors.Is(err, ErrClaimLost) {
				t.Fatal("stale checkpoint", err)
			}
		}
	}
	check(t, current.apply(ctx, pg.WrapTx(tx), resolution{}))
}
