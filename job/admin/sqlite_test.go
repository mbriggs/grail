package admin_test

import (
	"context"
	"slices"
	"testing"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/job/sqlite"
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
		if err := q.Pause(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	names, err := admin.SQLiteQueues(ctx, db)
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
		if n, err := admin.SQLitePruneProcesses(ctx, db, 1); n != 0 || err != nil {
			t.Fatal(n, err)
		}
	}
	if len(events) != 1 || events[0].Kind != job.ProcessesPruned || events[0].Err != nil {
		t.Fatal(events)
	}
}
