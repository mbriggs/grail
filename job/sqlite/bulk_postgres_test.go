//go:build !grail_sqlite

package sqlitejob

import (
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestPostgresBulkAdmission(t *testing.T) {
	ctx := t.Context()
	db := testdb.Postgres(t, job.Migrations())
	id, err := job.StartBatch(ctx, pg.Wrap(db), job.BatchOptions{}, func(tx record.Tx, id job.BatchID) error {
		return job.Queue[int]("labels").EnqueueBatch(ctx, tx, bulkLabels(id))
	})
	mustOK(t, err)
	var kept string
	mustOK(t, db.QueryRow(ctx, "SELECT string_agg(priority::text,',' ORDER BY id) FROM grail_jobs.pending WHERE batch_id=$1", id).Scan(&kept))
	if kept != "0,1,2,3,4" {
		t.Fatal(kept)
	}
	b, err := jobadmin.Batch(ctx, pg.Wrap(db), id)
	mustOK(t, err)
	if b.Total != 6 || b.Pending != 5 || b.Completed != 1 {
		t.Fatal(b)
	}
	s, err := job.Queue[any]("labels").Stats(ctx, pg.Wrap(db))
	mustOK(t, err)
	if s.Ready != 3 || s.Blocked != 1 || s.Scheduled != 1 {
		t.Fatal(s)
	}
}
