package job

import (
	"context"
	"testing"
	"time"

	pgtest "github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

// A poll also admits waiting jobs, which locks their concurrency keys. Those locks must be
// gone before the handler runs, or they hold up everybody else who enqueues with the key.
func TestHandlerHoldsNoOtherKeys(t *testing.T) {
	t.Parallel()
	eachPoll(t, func(t *testing.T, build func(record.DB, Handler) Poll) {
		const lane Queue[int] = "lane"
		raw := pgtest.Postgres(t, Migrations())
		db, ctx := pg.Wrap(raw), t.Context()
		keyed := Options{Priority: 1, Concurrency: Concurrency{Key: "shared", Limit: 2}}
		later := keyed
		later.At = time.Now().Add(time.Hour)
		check(t, lane.SubmitWith(ctx, db, 2, later))
		// It becomes due without being admitted, as when its time comes.
		_, err := raw.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()-interval '1 second'")
		check(t, err)
		var waiting bool
		check(t, raw.QueryRow(ctx, "SELECT admission_id IS NULL FROM grail_jobs.pending").Scan(&waiting))
		if !waiting {
			t.Fatal("the keyed job was admitted before the poll")
		}
		enqueueOne(t, db, lane, 1)
		poll := build(db, Runner[int]{Queue: lane}.HandleTx(func(ctx context.Context, _ record.Tx, _ int64, n int) error {
			if n != 1 {
				t.Error("ran", n)
			}
			short, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			return lane.SubmitWith(short, db, 3, keyed)
		}))
		if worked, err := poll(ctx); !worked || err != nil {
			t.Error("enqueueing with the key during the handler:", worked, err)
		}
	})
}
