package chat

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/storage"
)

const importQueue sqlitejob.Queue[int64] = "campfire.import"
const stalledAfter = 10 * time.Minute

func recentImports() sqlite.Relation[ImportRun] {
	return ImportRuns.Where(ImportRuns.UpdatedAt.Gte(time.Now().Add(-stalledAfter).UnixMicro()))
}

// RunningImport returns the administrator's redirect destination, or nil.
func RunningImport(ctx context.Context, db sqlite.DB) (*ImportRun, error) {
	r, err := recentImports().Where(ImportRuns.Status.In("pending", "processing")).LastPtr(ctx, db)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

func ImportProgress(ctx context.Context, db sqlite.DB, id int64) (ImportRun, error) {
	r, err := ImportRuns.Find(ctx, db, id)
	if err != nil || r.UpdatedAt >= time.Now().Add(-stalledAfter).UnixMicro() {
		return r, err
	}
	if r.Status == "pending" {
		busy, err := recentImports().Where(ImportRuns.Status.Eq("processing")).Exists(ctx, db)
		if err != nil || busy {
			return r, err
		}
	}
	if r.Status == "processing" || r.Status == "pending" {
		r.Failure = "stalled"
	}
	return r, nil
}

// The check and enqueue share the same writer transaction. Two tabs
// submitting concurrently both land on the same progress page.
func queueImport(ctx context.Context, db *sql.DB, actor int64, prepare func(*sqlite.Tx) (ImportRun, error)) (int64, error) {
	var id int64
	err := accounts.Administer(ctx, db, actor, func(tx *sqlite.Tx) error {
		current, err := RunningImport(ctx, tx)
		if err != nil {
			return err
		}
		if current != nil {
			id = current.ID
			return nil
		}
		run, err := prepare(tx)
		if err != nil {
			return err
		}
		id = run.ID
		if run.Status != "pending" {
			return nil
		}
		return importQueue.Enqueue(ctx, tx, id)
	})
	return id, err
}

func StartImport(ctx context.Context, db *sql.DB, actor int64, upload *storage.Upload) (int64, error) {
	return queueImport(ctx, db, actor, func(tx *sqlite.Tx) (ImportRun, error) {
		if upload == nil || upload.File == nil || upload.Size < 0 {
			return ImportRun{}, ErrBody
		}
		r, err := ImportRuns.Create(ctx, tx, ImportRuns.CreatorID.Set(actor), ImportRuns.ByteSize.Set(upload.Size), ImportRuns.UpdatedAt.Set(time.Now().UnixMicro()))
		if err != nil {
			return ImportRun{}, err
		}
		return r, storeParts(ctx, tx, r.ID, upload, upload.Size, "INSERT INTO import_parts(import_run_id,position,data) VALUES(?,?,?)")
	})
}

func RetryImport(ctx context.Context, db *sql.DB, actor, id int64) (int64, error) {
	return queueImport(ctx, db, actor, func(tx *sqlite.Tx) (ImportRun, error) {
		r, err := ImportProgress(ctx, tx, id)
		if err != nil || r.Failure == "" {
			return r, err
		}
		r, err = ImportRuns.Update(ctx, tx, id, ImportRuns.Status.Set("pending"), ImportRuns.Failure.Set(""), ImportRuns.UpdatedAt.Set(time.Now().UnixMicro()))
		if err != nil {
			return ImportRun{}, err
		}
		return r, refreshImports(ctx, tx)
	})
}

// The queue can redeliver its own job before the application stall timer
// expires. A new attempt fences the previous worker on every write. Other
// jobs, including duplicates for the same import, must still wait.
func claimImport(ctx context.Context, db *sql.DB, id, jobID int64) (ImportRun, error) {
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (ImportRun, error) {
		busy, err := recentImports().Where(ImportRuns.Status.Eq("processing"),
			ImportRuns.ID.Ne(id).Or(ImportRuns.JobID.Ne(jobID))).Exists(ctx, tx)
		if err != nil || busy {
			return ImportRun{}, err
		}
		r, err := ImportRuns.Find(ctx, tx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return ImportRun{}, nil
		}
		if err != nil || r.Status != "pending" && r.Status != "processing" {
			return ImportRun{}, err
		}
		return ImportRuns.Update(ctx, tx, id, ImportRuns.Status.Set("processing"),
			ImportRuns.JobID.Set(jobID), ImportRuns.Attempt.Set(r.Attempt+1),
			ImportRuns.RoomsImported.Set(0), ImportRuns.RoomsTotal.Set(0), ImportRuns.UpdatedAt.Set(time.Now().UnixMicro()))
	})
}
