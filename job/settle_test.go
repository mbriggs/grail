package job

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
)

// A callback that has dealt with a failure can take the job off the list. It still counts
// as failed, and its writes stand or fall with the removal.
func TestSettle(t *testing.T) {
	t.Parallel()
	refused := errors.New("refused")
	type test struct {
		cause   error
		late    bool
		garbled bool
		crashed bool // The worker died in the last attempt.
		open    bool // A call with Once never reported back.
		batch   bool
		stop    func(Stop) error
		left    int // Jobs among the failures.
		marks   int // Rows the callback wrote.
	}
	settle := func(s Stop) error { s.Settle(); return nil }
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		_, err := db.Exec(ctx, "CREATE TABLE marks(id integer)")
		check(t, err)
		count := func(query string) (n int) {
			t.Helper()
			check(t, record.ScanRow(ctx, db, query, nil, &n))
			return n
		}
		pending, effects := "grail_jobs.pending", "grail_jobs.effects"
		if isSQLite(db) {
			pending, effects = "grail_jobs_pending", "grail_jobs_effects"
		}
		for name, tt := range map[string]test{
			"settled":         {cause: refused, stop: settle, marks: 1},
			"in a batch":      {cause: refused, stop: settle, marks: 1, batch: true},
			"too late":        {late: true, stop: settle, marks: 1},
			"not decoded":     {garbled: true, stop: settle, marks: 1},
			"crashed":         {crashed: true, stop: settle, marks: 1},
			"open call":       {crashed: true, open: true, stop: settle, left: 1, marks: 1},
			"kept":            {cause: refused, stop: func(Stop) error { return nil }, left: 1, marks: 1},
			"callback failed": {cause: refused, stop: func(s Stop) error { s.Settle(); return errors.New("no room") }, left: 1},
			"callback panics": {cause: refused, stop: func(s Stop) error { s.Settle(); panic("no room") }, left: 1},
			"unknown outcome": {cause: ErrOutcomeUnknown, stop: settle, left: 1, marks: 1},
		} {
			for _, transactional := range []bool{false, true} {
				label := fmt.Sprintf("%s, transactional %v", name, transactional)
				q := Queue[string](strings.ReplaceAll(name, " ", "_") + fmt.Sprint(transactional))
				r := Runner[string]{Queue: q, Attempts: 1, OnStop: func(ctx context.Context, tx record.Tx, _ *string, s Stop) error {
					if _, execErr := tx.Exec(ctx, "INSERT INTO marks VALUES(1)"); execErr != nil {
						return execErr
					}
					return tt.stop(s)
				}}
				h := r.Handle(func(context.Context, int64, string) error { return tt.cause })
				if transactional {
					h = r.HandleTx(func(context.Context, record.Tx, int64, string) error { return tt.cause })
				}
				var options Options
				if tt.late {
					options.StartWithin = time.Minute
				}
				var batch BatchID
				switch {
				case tt.batch:
					batch, err = StartBatch(ctx, db, BatchOptions{}, func(tx record.Tx, id BatchID) error {
						return q.EnqueueWith(ctx, tx, "ada", Options{Batch: id})
					})
					check(t, err)
				case tt.garbled:
					check(t, Queue[int](q).Submit(ctx, db, 1))
				default:
					check(t, q.SubmitWith(ctx, db, "ada", options))
				}
				if tt.late {
					makeLate(t, db)
				}
				if tt.crashed {
					loseClaim(t, db)
				}
				if tt.open {
					_, err = db.Exec(ctx, "INSERT INTO "+effects+"(key,attempt,queue,job_id) SELECT queue,'a',queue,id FROM "+pending)
					check(t, err)
				}
				var kinds []EventKind
				reports := 0
				watched := report.WithSubscriber(ctx, "tracker", func(context.Context, report.Event) { reports++ })
				watched = WithObserver(watched, func(_ context.Context, e Event) { kinds = append(kinds, e.Kind) })
				worked, pollErr := pollHandler(t, watched, db, h)
				if !worked {
					t.Fatal(label, "found no job")
				}
				// Settle changes where the job ends, and Poll still returns what went wrong.
				if tt.cause != nil && !errors.Is(pollErr, tt.cause) {
					t.Errorf("%s: Poll returned %v", label, pollErr)
				}
				// A late job is discarded whatever OnStop does, and nothing broke.
				end, wantReports := Failed, 1
				if tt.late {
					end, wantReports = Discarded, 0
				}
				if left, marks := count("SELECT count(*) FROM "+pending), count("SELECT count(*) FROM marks"); left != tt.left || marks != tt.marks || !slices.Contains(kinds, end) || reports != wantReports {
					t.Errorf("%s: %d jobs, %d marks, %d reports, events %v", label, left, marks, reports, kinds)
				}
				if tt.batch {
					b, batchErr := jobadmin.Batch(ctx, db, batch)
					check(t, batchErr)
					if b.Total != 1 || b.Failed != 1 || b.Completed != 0 {
						t.Errorf("%s: %+v", label, b)
					}
				}
				_, err = db.Exec(ctx, "DELETE FROM "+pending)
				check(t, err)
				_, err = db.Exec(ctx, "DELETE FROM marks")
				check(t, err)
			}
		}
	})
	Stop{}.Settle() // An application's own test may call its callback with a plain Stop.
}
