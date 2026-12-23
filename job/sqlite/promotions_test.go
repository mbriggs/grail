package sqlitejob

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestAutomaticPromotions(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"complete", "retry", "park", "discard", "transaction", "rollback", "expire", "select", "clear", "page", "savepoint"} {
		t.Run(mode, func(t *testing.T) {
			db, other := openQueue(t)
			const a Queue[int] = "labels"
			const b Queue[int] = "audit"
			opts := job.Options{Concurrency: job.Concurrency{Group: "output", Key: "printer"}}
			mustOK(t, a.SubmitWith(t.Context(), sqlite.Wrap(db), 1, opts))
			mustOK(t, b.SubmitWith(t.Context(), sqlite.Wrap(db), 2, opts))
			var id int64
			mustOK(t, db.QueryRowContext(t.Context(), "SELECT id FROM grail_jobs_pending WHERE admission='blocked'").Scan(&id))
			var events []job.Event
			ctx := job.WithObserver(t.Context(), func(eventCtx context.Context, e job.Event) {
				events = append(events, e)
				if e.Kind == job.ReleaseBlocked {
					var state string
					if err := other.QueryRowContext(eventCtx, "SELECT admission FROM grail_jobs_pending WHERE id=?", e.JobID).Scan(&state); err != nil || state != "ready" {
						t.Errorf("uncommitted release %s %v", state, err)
					}
				}
			})
			failed := errors.New("printer offline")
			switch mode {
			case "clear", "page":
				var n int64
				var err error
				if mode == "page" {
					n, err = a.ClearReadyInBatches(ctx, sqlite.Wrap(db), 1)
				} else {
					n, err = a.clearReady(ctx, db)
				}
				if err != nil || n != 1 || len(events) != 2 || events[1].Kind != job.ClearReady || events[1].Affected != 1 {
					t.Fatal(n, err, events)
				}
			case "savepoint":
				for _, end := range []error{failed, nil} {
					events = nil
					_, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
						n, err := a.clearReady(ctx, tx)
						if err != nil || n != 1 || len(events) != 1 || !events[0].InTransaction {
							t.Fatal(n, err, events)
						}
						return 0, end
					})
					if !errtree.Exact(err, end) || end != nil && len(events) != 1 {
						t.Fatal(err, events)
					}
				}
			case "expire", "select":
				_, err := db.ExecContext(t.Context(), "UPDATE grail_jobs_pending SET reserved_until=0 WHERE reserved_until IS NOT NULL")
				mustOK(t, err)
				handle := func(context.Context, int64, int) error { return nil }
				poll := b.Handle(handle).mustPoll(t, db)
				if mode == "select" {
					poll, err = Select(sqlite.Wrap(db), nil, Runner[int]{Queue: a}.Handle(handle), Runner[int]{Queue: b}.Handle(handle))
					mustOK(t, err)
				}
				if ok, err := poll(ctx); err != nil || !ok || len(events) != 5 || events[0].Kind != job.ReleaseBlocked || events[1].Kind != job.Claim || events[1].JobID != id || events[3].JobID == id || events[3].Queue != string(a) {
					t.Fatal(ok, err, events)
				}
			case "transaction", "rollback":
				_, err := db.ExecContext(t.Context(), "PRAGMA foreign_keys=ON;CREATE TABLE parent(id INTEGER PRIMARY KEY);CREATE TABLE child(id REFERENCES parent DEFERRABLE INITIALLY DEFERRED)")
				mustOK(t, err)
				ok, err := a.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, _ int) error {
					if mode == "rollback" {
						_, execErr := tx.Exec(ctx, "INSERT INTO child VALUES(1)")
						return execErr
					}
					return nil
				}).mustPoll(t, db)(ctx)
				if !ok {
					t.Fatal(err)
				}
				if mode == "rollback" {
					if err == nil || len(events) != 3 || events[2].Kind != job.Interrupted {
						t.Fatal(err, events)
					}
					checkCounts(t, other, b, job.Stats{Blocked: 1})
					return
				}
				mustOK(t, err)
			default:
				r := Runner[int]{Queue: a, Attempts: 1}
				if mode == "retry" {
					r.Attempts = 2
					r.Wait = time.Hour
				}
				if mode == "discard" {
					r.Rules = []Rule[int]{{Discard: true, Match: func(error) bool { return true }}}
				}
				ok, err := r.Handle(func(context.Context, int64, int) error {
					if mode == "complete" {
						return nil
					}
					return failed
				}).mustPoll(t, db)(ctx)
				want := map[string]job.EventKind{"retry": job.RetryScheduled, "park": job.Failed, "discard": job.Discarded, "complete": job.Completed}
				if len(events) != 4 || events[3].Kind != want[mode] {
					t.Fatal(events)
				}
				if !ok || errors.Is(err, failed) != (mode == "retry" || mode == "park") {
					t.Fatal(ok, err)
				}
			}
			var found int
			for _, e := range events {
				if e.Kind == job.ReleaseBlocked && e.JobID == id && e.Queue == string(b) && e.Released && !e.InTransaction && len(e.ConcurrencyDigest) == 64 {
					found++
				}
			}
			if found != 1 {
				t.Fatal(events)
			}
		})
	}
}

func BenchmarkWorkerObservation(b *testing.B) {
	for _, mode := range []string{"idle", "plain", "handoff"} {
		for _, observe := range []bool{false, true} {
			name := "off"
			if observe {
				name = "on"
			}
			b.Run(mode+"/"+name, func(b *testing.B) {
				db, _ := openQueue(b)
				const q Queue[int] = "labels"
				ctx := b.Context()
				releases := 0
				if observe {
					ctx = job.WithObserver(ctx, func(_ context.Context, e job.Event) {
						if e.Kind == job.ReleaseBlocked {
							releases++
						}
					})
				}
				poll := q.Handle(func(context.Context, int64, int) error { return nil }).mustPoll(b, db)
				var opts job.Options
				if mode == "handoff" {
					opts.Concurrency = job.Concurrency{Key: "printer"}
					if err := q.SubmitWith(ctx, sqlite.Wrap(db), 1, opts); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportAllocs()
				for b.Loop() {
					if mode != "idle" {
						if err := q.SubmitWith(ctx, sqlite.Wrap(db), 1, opts); err != nil {
							b.Fatal(err)
						}
					}
					if ok, err := poll(ctx); err != nil || ok != (mode != "idle") {
						b.Fatal(ok, err)
					}
				}
				if observe && mode == "handoff" && releases != b.N {
					b.Fatal(releases, b.N)
				}
			})
		}
	}
}

func TestPartialClearPromotions(t *testing.T) {
	t.Parallel()
	db, other := openQueue(t)
	const q Queue[int] = "labels"
	for _, key := range []string{"one", "two"} {
		for i := range 2 {
			mustOK(t, q.SubmitWith(t.Context(), sqlite.Wrap(db), i, job.Options{Concurrency: job.Concurrency{Key: key}}))
		}
	}
	_, err := db.ExecContext(t.Context(), "CREATE TRIGGER reject_second BEFORE DELETE ON grail_jobs_pending WHEN old.id=3 BEGIN SELECT RAISE(ABORT,'second page');END")
	mustOK(t, err)
	var events []job.Event
	ctx := job.WithObserver(t.Context(), func(_ context.Context, e job.Event) { events = append(events, e) })
	n, err := q.ClearReadyInBatches(ctx, sqlite.Wrap(db), 1)
	if n != 1 || err == nil || len(events) != 2 || events[0].Kind != job.ReleaseBlocked || events[0].JobID != 2 || events[1].Kind != job.ClearReady || events[1].Affected != 1 || events[1].Err == nil {
		t.Fatal(n, err, events)
	}
	checkCounts(t, other, q, job.Stats{Ready: 2, Blocked: 1})
}
