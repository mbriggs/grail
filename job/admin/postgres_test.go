package admin_test

import (
	"errors"
	"testing"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

// Reject a SQLite pool before attempting PostgreSQL catalog or worker SQL.
func TestPostgresInspectionDialect(t *testing.T) {
	db := sqlite.Wrap(testdb.SQLite(t))
	ctx := t.Context()
	const q job.Queue[int] = "stock"
	dispatcher := job.Dispatcher{}
	check := func(_ any, err error) {
		t.Helper()
		if !errors.Is(err, record.ErrDialectMismatch) {
			t.Fatalf("expected dialect mismatch, got %v", err)
		}
	}
	check(q.Stats(ctx, db))
	check(q.Failures(ctx, db, 0, 1))
	check(q.DispatchNext(ctx, db, 1))
	check(q.ClearReadyInBatches(ctx, db, 1))
	check(dispatcher.DispatchNext(ctx, db))
	check(dispatcher.SweepBlocked(ctx, db))
	check(dispatcher.SweepBatches(ctx, db))
	check((job.Dispatcher{}).BatchMaintenance(db)(ctx))
}
