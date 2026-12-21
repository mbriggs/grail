package job

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

// Compare a dispatch page with the first N eligible rows in due order.
// Hold capacity locks in a separate transaction and roll back each page
// so every schedule starts from exactly the same committed backlog.
func TestAdmissionHistories(t *testing.T) {
	t.Parallel()
	runCase := testcases.Expect(t, 1<<3)
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	keys := []Concurrency{{Group: "team", Key: "a"}, {Group: "team", Key: "b"}, {Group: "team", Key: "c"}}
	backlog := []int{0, 0, 0, 1, 2, 1}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		for i, k := range backlog {
			q := Queue[int]("mail")
			if i == 4 {
				q = "export"
			}
			if err := q.EnqueueWith(ctx, pg.WrapTx(tx), i, Options{At: time.Now().Add(time.Hour), Concurrency: keys[k]}); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
		return err
	}))
	for mask := 0; mask < 1<<len(keys); mask++ {
		runCase(fmt.Sprintf("locks_%03b", mask), func(t *testing.T) {
			holder, err := db.Begin(ctx)
			check(t, err)
			defer testdb.RollbackContext(ctx, t, holder)
			for k, key := range keys {
				if mask&(1<<k) != 0 {
					tag, err := holder.Exec(ctx, "SELECT FROM grail_jobs.key_limits WHERE digest=$1 FOR UPDATE", key.digest(""))
					check(t, err)
					if tag.RowsAffected() != 1 {
						t.Fatal("missing capacity row")
					}
				}
			}
			runPage := testcases.Expect(t, 2*3)
			for _, global := range []bool{true, false} {
				for size := 1; size <= 3; size++ {
					runPage(fmt.Sprintf("global_%t/size_%d", global, size), func(t *testing.T) {
						tx, err := db.Begin(ctx)
						check(t, err)
						defer testdb.RollbackContext(ctx, t, tx)
						checkDispatchPage(t, ctx, tx, backlog, mask, global, size)
					})
				}
			}
		})
	}
}

func TestCallbackUsesReleasedSlot(t *testing.T) {
	t.Parallel()
	runCase := testcases.Expect(t, 2)
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	key := Concurrency{Group: "shared", Key: "user", DiscardOnConflict: true}
	for _, kind := range []string{"failure", "finish"} {
		runCase(kind, func(t *testing.T) {
			tx, err := db.Begin(ctx)
			check(t, err)
			defer testdb.RollbackContext(ctx, t, tx)
			cb := BatchCallback{Queue: "notify", Concurrency: key}
			var opts BatchOptions
			if kind == "failure" {
				opts.OnFailure = cb
			} else {
				opts.OnFinish = cb
			}
			id, err := StartBatch(ctx, pg.Wrap(tx), opts, func(tx record.Tx, id BatchID) error {
				return Queue[int]("task").EnqueueWith(ctx, tx, 1, Options{Batch: id, Concurrency: key})
			})
			check(t, err)
			c, err := takeTx(ctx, pg.WrapTx(tx), "task", 0)
			check(t, err)
			check(t, c.apply(ctx, pg.WrapTx(tx), resolution{action: park, cause: errors.New("failed")}))
			status, err := jobadmin.Batch(ctx, pg.Wrap(tx), id)
			check(t, err)
			if status.FinishedAt == nil || status.Failed != 1 {
				t.Fatal(status)
			}
			if _, err := takeTx(ctx, pg.WrapTx(tx), "notify", 0); err != nil {
				t.Fatal("lost callback", err)
			}
		})
	}
}

func checkDispatchPage(t *testing.T, ctx context.Context, tx pgx.Tx, backlog []int, mask int, global bool, size int) {
	var err error
	var want []int
	for i, k := range backlog {
		if mask&(1<<k) == 0 && (global || i != 4) && len(want) < size {
			want = append(want, i)
		}
	}
	var n int
	if global {
		n, err = (Dispatcher{BatchSize: size}).DispatchNext(ctx, pg.Wrap(tx))
	} else {
		n, err = Queue[any]("mail").DispatchNext(ctx, pg.Wrap(tx), size)
	}
	check(t, err)
	rows, err := tx.Query(ctx, "SELECT payload::int FROM grail_jobs.pending WHERE admission_id IS NOT NULL ORDER BY id")
	check(t, err)
	got, err := pgx.CollectRows(rows, pgx.RowTo[int])
	check(t, err)

	if n != len(want) || !slices.Equal(want, got) {
		t.Errorf("global=%v size=%d got %v (%d), want %v", global, size, got, n, want)
	}
}
