package sqlitejob

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestTypedQueue(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	records := sqlite.Wrap(db)
	const q Queue[string] = "labels"
	if err := Queue[string]("").Submit(ctx, records, ""); !errors.Is(err, errSchedule) {
		t.Fatal(err)
	}
	if _, ok := errors.AsType[*json.SemanticError](Queue[chan int](q).Submit(ctx, records, make(chan int))); !ok {
		t.Fatal("expected serialization error")
	}
	const label = "Tea\x00Coffee"
	if err := q.Submit(ctx, records, label); err != nil {
		t.Fatal(err)
	}
	first, err := takeLease(ctx, db, string(q))
	if err != nil || first.Attempt != 1 {
		t.Fatal(first, err)
	}
	calls := 0
	handle := func(_ context.Context, id int64, got string) error {
		calls++
		if id != first.ID || got != label {
			t.Errorf("got job %d, label %q", id, got)
		}
		return nil
	}
	q.Handle(nil).checkInvalid(t, db)
	q.Handle(handle).checkInvalid(t, nil)
	Queue[string]("").Handle(handle).checkInvalid(t, db)
	poll := q.Handle(handle).mustPoll(t, other)
	if worked, err := poll(ctx); worked || err != nil {
		t.Fatal(worked, err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=0 WHERE id=?", first.ID); err != nil {
		t.Fatal(err)
	}
	if worked, err := poll(ctx); !worked || err != nil || calls != 1 {
		t.Fatal(worked, err, calls)
	}
	if err := first.complete(ctx, db); !errors.Is(err, jobrun.ErrClaimLost) {
		t.Fatal(err)
	}
}

type brokenLabel struct{}

func (*brokenLabel) UnmarshalJSON([]byte) error { panic("private decoder detail") }

// A syntax error in a printer response can be transient. Only errors
// decoding the persisted job arguments should bypass normal retries.
func TestTypedFailureBudget(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"type", "panic", "printer"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			var events []report.Event
			ctx := report.WithSubscriber(t.Context(), "labels", func(_ context.Context, e report.Event) {
				events = append(events, e)
			})
			db, other := openQueue(t)
			const q Queue[string] = "labels"
			payload := []byte(`"tea"`)
			if kind == "type" {
				payload = []byte("42")
			}
			if err := enqueue(ctx, db, string(q), payload); err != nil {
				t.Fatal(err)
			}
			calls := 0
			poll := q.Handle(func(context.Context, int64, string) error {
				calls++
				return json.Unmarshal([]byte("{"), new(any))
			}).mustPoll(t, db)
			budget, wantCalls := 1, 0
			if kind == "panic" {
				poll = Queue[brokenLabel](q).Handle(func(context.Context, int64, brokenLabel) error {
					t.Fatal("handler received undecodable label")
					return nil
				}).mustPoll(t, db)
			} else if kind == "printer" {
				budget, wantCalls = 5, 5
			}
			for attempt := 1; attempt <= budget; attempt++ {
				worked, err := poll(ctx)
				if !worked || err == nil || strings.Contains(err.Error(), "private decoder detail") {
					t.Fatal(worked, err)
				}
				if errors.Is(err, jobrun.ErrInvalidPayload) != (kind != "printer") {
					t.Fatal("wrong failure classification", err)
				}
				var attempts int
				var parked bool
				var last string
				row := other.QueryRowContext(ctx, "SELECT attempts,failed_at IS NOT NULL,last_error FROM grail_jobs_pending WHERE token IS NULL")
				if scanErr := row.Scan(&attempts, &parked, &last); scanErr != nil {
					t.Fatal(scanErr)
				}
				if attempts != attempt || parked != (attempt == budget) || last != err.Error() || (!parked && len(events) != 0) {
					t.Fatal(attempts, parked, last, err, len(events))
				}
				expireContext(t, ctx, other)
			}
			if worked, err := poll(ctx); worked || err != nil || calls != wantCalls || len(events) != 1 {
				t.Fatal(worked, err, calls, len(events))
			}
		})
	}
}

var migratedQueue = testdb.SQLiteTemplate(Migrations())

func openQueue(t testing.TB) (*sql.DB, *sql.DB) {
	t.Helper()
	// Copy the migrated schema, then reopen it with this fixture's own settings.
	template := migratedQueue(t)
	path := testdb.SQLitePath(t, template)
	testcases.Close(t, template)
	open := func() *sql.DB {
		t.Helper()
		db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(0)&_txlock=immediate")
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { testcases.Close(t, db) })
		return db
	}
	return open(), open()
}

func expire(t *testing.T, db *sql.DB) {
	t.Helper()
	expireContext(t, t.Context(), db)
}

func expireContext(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=0"); err != nil {
		t.Fatal(err)
	}
}

func TestScheduledAttempts(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	records := sqlite.Wrap(db)
	const queue Queue[string] = "q"
	due := time.Date(2050, 1, 1, 0, 0, 0, 1, time.UTC)
	if err := queue.SubmitWith(ctx, records, "later", job.Options{At: due}); err != nil {
		t.Fatal(err)
	}
	if err := queue.SubmitWith(ctx, records, "never", job.Options{At: due.AddDate(8000, 0, 0)}); !errors.Is(err, errSchedule) {
		t.Fatal(err)
	}
	if err := queue.Submit(ctx, records, "now"); err != nil {
		t.Fatal(err)
	}
	r := Runner[string]{Queue: queue, Attempts: 2, Wait: time.Hour + 1}
	failure := errors.New("offline")
	var id int64
	calls := 0
	run := func(want bool, wantErr error) {
		t.Helper()
		poll := r.Handle(func(ctx context.Context, key int64, payload string) error {
			if id == 0 {
				id = key
			}
			if id != key || payload != "now" {
				t.Fatal(key, string(payload))
			}
			calls++
			switch calls {
			case 1:
				return failure
			case 2:
				panic("offline again")
			}
			return nil
		}).mustPoll(t, db)
		worked, err := poll(ctx)
		if worked != want {
			t.Fatal(worked, err)
		}
		if calls == 2 && worked {
			if err == nil || !strings.Contains(err.Error(), "offline again") {
				t.Fatal(err)
			}
		} else if !errors.Is(err, wantErr) {
			t.Fatal(err)
		}
	}
	run(true, failure)
	run(false, nil)
	var at int64
	var last string
	var attempts int
	if err := db.QueryRowContext(ctx, "SELECT available_at-CAST(unixepoch('subsec')*1000 AS INTEGER),attempts,last_error FROM grail_jobs_pending WHERE id=?", id).Scan(&at, &attempts, &last); err != nil || at <= 0 || at > 3600001 || attempts != 1 || last != "offline" {
		t.Fatal(at, attempts, last, err)
	}
	if _, err := other.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=0 WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	run(true, nil)
	run(false, nil)
	if err := db.QueryRowContext(ctx, "SELECT attempts,last_error FROM grail_jobs_pending WHERE failed_at IS NOT NULL AND token IS NULL").Scan(&attempts, &last); err != nil || attempts != 2 || !strings.Contains(last, "offline again") {
		t.Fatal(attempts, last, err)
	}
	failures, err := queue.Failures(ctx, records, 0, 1)
	if err != nil || len(failures) != 1 || failures[0].JobID != id {
		t.Fatal(failures, err)
	}
	for _, want := range []bool{true, false} {
		if ok, err := queue.Retry(ctx, sqlite.Wrap(other), failures[0].FailureID); err != nil || ok != want {
			t.Fatal(ok, err)
		}
	}
	run(true, nil)
	run(false, nil)
	if calls != 3 {
		t.Fatal(calls)
	}
}

func TestFailureGeneration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	records := sqlite.Wrap(db)
	const queue Queue[int] = "labels"
	const wrong Queue[int] = "other"
	failure := errors.New("a\x00\xff" + strings.Repeat("🍵", 10000))
	want := "a��" + strings.Repeat("🍵", 8189)
	r := Runner[int]{Queue: queue, Attempts: 2}
	park := func() {
		t.Helper()
		for i := 1; i <= 2; i++ {
			worked, err := r.Handle(func(context.Context, int64, int) error { return failure }).mustPoll(t, db)(ctx)
			if !worked || !errors.Is(err, failure) {
				t.Fatal(worked, err)
			}
			var last string
			if err := other.QueryRowContext(ctx, "SELECT last_error FROM grail_jobs_pending WHERE queue='labels' ORDER BY id DESC LIMIT 1").Scan(&last); err != nil || last != want {
				t.Fatal(err, len(last))
			}
			expireContext(t, ctx, other)
		}
	}
	for i := range 2 {
		if err := queue.Submit(ctx, records, i); err != nil {
			t.Fatal(err)
		}
		park()
	}
	page := func(after int64) Failure {
		t.Helper()
		a, err := queue.Failures(ctx, sqlite.Wrap(other), after, 1)
		if err != nil || len(a) != 1 || a[0].Attempts != 2 || a[0].LastError != want || a[0].FailedAt.IsZero() {
			t.Fatal(err, len(a))
		}
		return a[0]
	}
	if _, err := queue.Failures(ctx, records, 0, 0); err == nil {
		t.Fatal("accepted empty page")
	}
	if _, err := queue.Retry(ctx, records, FailureID{}); err == nil {
		t.Fatal("accepted empty failure ID")
	}
	if rows, err := wrong.Failures(ctx, records, 0, 1); err != nil || len(rows) != 0 {
		t.Fatal(err, len(rows))
	}
	first := page(0)
	second := page(first.JobID)
	if ok, err := wrong.Retry(ctx, sqlite.Wrap(other), second.FailureID); ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := queue.Retry(ctx, sqlite.Wrap(other), second.FailureID); !ok || err != nil {
		t.Fatal(ok, err)
	}
	park()
	if ok, err := queue.Retry(ctx, records, second.FailureID); ok || err != nil {
		t.Fatal(ok, err)
	}
	latest := page(first.JobID)
	if latest.JobID != second.JobID || latest.Generation != second.Generation+1 {
		t.Fatal(latest.FailureID)
	}
	if ok, err := queue.Discard(ctx, sqlite.Wrap(other), second.FailureID); err != nil || ok {
		t.Fatal(ok, err)
	}
	if ok, err := queue.Discard(ctx, records, latest.FailureID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if rows, err := queue.Failures(ctx, sqlite.Wrap(other), 0, 2); err != nil || len(rows) != 1 || rows[0] != first {
		t.Fatal(len(rows), err)
	}
}

func TestPriorityRetry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	records := sqlite.Wrap(db)
	const q Queue[int] = "labels"
	for value, opts := range []job.Options{{}, {Priority: -2}, {Priority: -2}, {Priority: -5, At: time.Now().Add(time.Hour)}, {Priority: 3}} {
		if err := q.SubmitWith(ctx, records, value, opts); err != nil {
			t.Fatal(err)
		}
	}
	offline := errors.New("offline")
	runner := Runner[int]{Queue: q, Attempts: 1}
	if worked, err := runner.Handle(func(_ context.Context, _ int64, value int) error {
		if value != 1 {
			t.Errorf("first job %d", value)
		}
		return offline
	}).mustPoll(t, other)(ctx); !worked || !errors.Is(err, offline) {
		t.Fatal(worked, err)
	}
	failed, err := q.Failures(ctx, records, 0, 1)
	if err != nil || len(failed) != 1 || failed[0].Priority != -2 {
		t.Fatal(failed, err)
	}
	if ok, err := q.Retry(ctx, records, failed[0].FailureID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	var values []int
	poll := q.Handle(func(_ context.Context, _ int64, value int) error {
		values = append(values, value)
		return nil
	}).mustPoll(t, other)
	for {
		ok, err := poll(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
	}
	if !slices.Equal(values, []int{1, 2, 0, 4}) {
		t.Fatal(values)
	}
}
