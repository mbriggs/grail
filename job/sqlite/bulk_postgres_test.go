//go:build !grail_sqlite

package sqlitejob

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
)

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
