package sqlitejob

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestBulkPages(t *testing.T) {
	db, other := openQueue(t)
	ctx, err := job.WithEnvironment(t.Context(), job.Environment{Locale: "fr"})
	mustOK(t, err)
	const q Queue[int] = "labels"
	var events []job.Event
	ctx = job.WithObserver(ctx, func(_ context.Context, e job.Event) {
		if e.Kind == job.EnqueueAll || e.Kind == job.Enqueue || e.Kind == job.EnqueueAt {
			events = append(events, e)
		}
	})
	values := make([]int, 257)
	for i := range values {
		values[i] = i
	}
	id, err := StartBatch(ctx, db, BatchOptions{}, func(tx *sqlite.Tx, id job.BatchID) error {
		if enqueueAllErr := q.EnqueueAll(ctx, tx, nil); enqueueAllErr != nil {
			return enqueueAllErr
		}
		return q.EnqueueAllWith(ctx, tx, values, Options{Batch: id, Priority: -3})
	})
	mustOK(t, err)
	if len(events) != 1 || events[0].Kind != job.EnqueueAll || events[0].Count != len(values) || !events[0].InTransaction || events[0].BatchID != id || events[0].Priority != -3 || events[0].Err != nil {
		t.Fatal(events)
	}
	status, err := BatchStatus(ctx, other, id)
	mustOK(t, err)
	if status.Pending != 257 || status.Total != 257 {
		t.Fatal(status)
	}
	var clocks, correct int
	mustOK(t, other.QueryRowContext(ctx, `SELECT count(distinct available_at),count(*) FROM grail_jobs_pending WHERE priority=-3 AND json_extract(environment,'$.locale')='fr' AND cast(payload as integer)=id-1`).Scan(&clocks, &correct))
	if clocks != 1 || correct != 257 {
		t.Fatal(clocks, correct)
	}
}

func TestBulkRollback(t *testing.T) {
	db, other := openQueue(t)
	ctx := t.Context()
	const q Queue[any] = "labels"
	_, err := db.ExecContext(ctx, `CREATE TRIGGER stop_label BEFORE INSERT ON grail_jobs_pending WHEN cast(new.payload as text)='999' BEGIN SELECT raise(ABORT,'printer offline'); END`)
	mustOK(t, err)
	finished, err := StartBatch(ctx, db, BatchOptions{}, func(*sqlite.Tx, job.BatchID) error { return nil })
	mustOK(t, err)
	id, err := StartBatch(ctx, db, BatchOptions{}, func(tx *sqlite.Tx, id job.BatchID) error {
		if enqueueErr := q.Enqueue(ctx, tx, 1); enqueueErr != nil {
			return enqueueErr
		}
		entries := make([]Entry[any], 257)
		for i := range entries {
			entries[i] = Entry[any]{Value: i, Options: Options{Batch: id, Concurrency: job.Concurrency{Key: "printer"}}}
		}
		for _, tc := range []struct {
			want error
			last Entry[any]
		}{
			{last: Entry[any]{Value: make(chan int)}, want: job.ErrSerialization},
			{last: Entry[any]{Value: 999}, want: nil},
			{last: Entry[any]{Value: 2, Options: Options{Batch: finished}}, want: job.ErrBatchFinished},
		} {
			entries[len(entries)-1] = tc.last
			enqueueBatchErr := q.EnqueueBatch(ctx, tx, entries)
			if enqueueBatchErr == nil || tc.want != nil && !errors.Is(enqueueBatchErr, tc.want) || tc.want == nil && !strings.Contains(enqueueBatchErr.Error(), "printer offline") {
				t.Fatalf("late failure: %v, want %v", enqueueBatchErr, tc.want)
			}
		}
		return q.EnqueueAll(ctx, tx, []any{2, 3})
	})
	mustOK(t, err)
	checkCounts(t, other, q, job.Stats{Ready: 3})
	b, err := BatchStatus(ctx, other, id)
	mustOK(t, err)
	if b.Total != 0 || b.FinishedAt == nil {
		t.Fatal(b)
	}
}

func bulkLabels(id job.BatchID) []job.Entry[int] {
	entries := make([]job.Entry[int], 6)
	for i, key := range []string{"", "a", "b", "", "b", "a"} {
		entries[i] = job.Entry[int]{Value: i, Options: job.Options{Batch: id, Priority: int32(i), Concurrency: job.Concurrency{Key: key, DiscardOnConflict: i == 5}}}
	}
	entries[3].Options.At = time.Now().Add(time.Hour).Truncate(time.Millisecond).Add(time.Nanosecond)
	return entries
}

func TestBulkAdmission(t *testing.T) {
	db, other := openQueue(t)
	ctx := t.Context()
	const q Queue[int] = "labels"
	var due time.Time
	id, err := StartBatch(ctx, db, BatchOptions{}, func(tx *sqlite.Tx, id job.BatchID) error {
		entries := bulkLabels(id)
		due = entries[3].Options.At
		return q.EnqueueBatch(ctx, tx, entries)
	})
	mustOK(t, err)
	checkCounts(t, other, q, job.Stats{Ready: 3, Blocked: 1, Scheduled: 1})
	b, err := BatchStatus(ctx, other, id)
	mustOK(t, err)
	if b.Total != 6 || b.Pending != 5 || b.Completed != 1 {
		t.Fatal(b)
	}
	var kept string
	mustOK(t, other.QueryRowContext(ctx, "SELECT group_concat(priority ORDER BY id) FROM grail_jobs_pending WHERE batch_id=?", id).Scan(&kept))
	if kept != "0,1,2,3,4" {
		t.Fatal(kept)
	}
	var ms int64
	mustOK(t, other.QueryRowContext(ctx, "SELECT available_at FROM grail_jobs_pending WHERE priority=3").Scan(&ms))
	if ms != due.UnixMilli()+1 {
		t.Fatal(ms, due)
	}
}

func solidQueueAdapter(t *testing.T, script string) string {
	t.Helper()
	queue := testcases.Reference(t, "GRAIL_SOLID_QUEUE_ROOT")
	rails := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	ctx := t.Context()
	ref := testdb.Postgres(t)
	cmd := testcases.Ruby(ctx, "-I"+queue+"/lib", "-I"+rails+"/activesupport/lib", "-I"+rails+"/activemodel/lib", "-I"+rails+"/activerecord/lib", "-I"+rails+"/activejob/lib", "-I"+rails+"/railties/lib", "../testdata/"+script)
	cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+ref.Config().ConnString())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestSolidQueueBulk(t *testing.T) {
	if got := solidQueueAdapter(t, "bulk.rb"); got != "3 1 1 0,1,2,3,4" {
		t.Fatal(got)
	}
}

func TestPostgresBulkAdmission(t *testing.T) {
	ctx := t.Context()
	db := testdb.Postgres(t, job.Migrations())
	id, err := job.StartBatch(ctx, db, job.BatchOptions{}, func(tx pgx.Tx, id job.BatchID) error {
		return job.Queue[int]("labels").EnqueueBatch(ctx, tx, bulkLabels(id))
	})
	mustOK(t, err)
	var kept string
	mustOK(t, db.QueryRow(ctx, "SELECT string_agg(priority::text,',' ORDER BY id) FROM grail_jobs.pending WHERE batch_id=$1", id).Scan(&kept))
	if kept != "0,1,2,3,4" {
		t.Fatal(kept)
	}
	b, err := id.Status(ctx, db)
	mustOK(t, err)
	if b.Total != 6 || b.Pending != 5 || b.Completed != 1 {
		t.Fatal(b)
	}
	s, err := job.Admin("labels").Stats(ctx, db)
	mustOK(t, err)
	if s.Ready != 3 || s.Blocked != 1 || s.Scheduled != 1 {
		t.Fatal(s)
	}
}
