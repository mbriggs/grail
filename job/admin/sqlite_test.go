package admin_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestSQLiteQueuesIncludesEmptyPausedQueues(t *testing.T) {
	ctx := t.Context()
	db := testdb.SQLite(t, sqlitejob.Migrations())
	const queue sqlitejob.Queue[string] = "labels"
	if err := queue.Submit(ctx, sqlite.Wrap(db), "tea"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []sqlitejob.Queue[string]{"archive", queue} {
		if err := q.Pause(ctx, sqlite.Wrap(db)); err != nil {
			t.Fatal(err)
		}
	}
	names, err := admin.Queues(ctx, sqlite.Wrap(db))
	if err != nil || !slices.Equal(names, []string{"archive", "labels"}) {
		t.Fatal(names, err)
	}
}

func TestSQLitePruneObserverScope(t *testing.T) {
	db := testdb.SQLite(t, sqlitejob.Migrations())
	var events []job.Event
	parent := job.WithObserver(t.Context(), func(_ context.Context, e job.Event) {
		events = append(events, e)
	})
	for _, ctx := range []context.Context{job.WithObserver(parent, nil), parent} {
		if n, err := admin.PruneProcesses(ctx, sqlite.Wrap(db), 1); n != 0 || err != nil {
			t.Fatal(n, err)
		}
	}
	if len(events) != 1 || events[0].Kind != job.ProcessesPruned || events[0].Err != nil {
		t.Fatal(events)
	}
}

// A dialect check must reject the handle before attempting any SQL.
type unsupportedHandle struct{ record.DB }

func (unsupportedHandle) Dialect() arel.Dialect { return arel.Dialect(200) }

func TestUnsupportedInspectionDialect(t *testing.T) {
	db := unsupportedHandle{}
	ctx := t.Context()
	check := func(_ any, err error) {
		t.Helper()
		if !errors.Is(err, record.ErrDialectMismatch) {
			t.Fatalf("expected dialect mismatch, got %v", err)
		}
	}
	check(admin.Queues(ctx, db))
	check(admin.Processes(ctx, db))
	check(admin.RecurringTasks(ctx, db))
	check(admin.Batch(ctx, db, 1))
	check(admin.Batches(ctx, db, 0, 1))
	check(admin.ClearBatches(ctx, db, time.Now(), 1))
	check(admin.ClearRecurring(ctx, db, time.Now(), 1))
	check(admin.PruneProcesses(ctx, db, 1))
}
