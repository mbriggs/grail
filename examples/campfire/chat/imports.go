package chat

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/storage"
)

const importQueue sqlitejob.Queue[int64] = "campfire.import"

// MaxImportBytes bounds archive storage and upload processing.
const MaxImportBytes int64 = 256 << 20

const stalledAfter = 10 * time.Minute

func recentImports() record.Collection[ImportRun] {
	return ImportRuns.Where(ImportRuns.UpdatedAt.Gte(time.Now().Add(-stalledAfter).UnixMicro()))
}

// RunningImport returns the administrator's redirect destination, or nil.
func RunningImport(ctx context.Context, db record.DB) (*ImportRun, error) {
	r, err := recentImports().Where(ImportRuns.Status.In("pending", "processing")).Last(ctx, db)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // No running import is a normal result.
	}
	return r, err
}

func ImportProgress(ctx context.Context, db record.DB, id int64) (ImportRun, error) {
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
func queueImport(ctx context.Context, db record.DB, actor int64, prepare func(record.Tx) (ImportRun, error)) (int64, error) {
	var id int64
	err := accounts.Administer(ctx, db, actor, func(tx record.Tx) error {
		_, err := ImportRuns.Where(ImportRuns.Status.Eq("failed"), ImportRuns.UpdatedAt.Lt(time.Now().Add(-7*24*time.Hour).UnixMicro())).DeleteAll(ctx, tx)
		if err != nil {
			return err
		}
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

func StartImport(ctx context.Context, db record.DB, actor int64, upload *storage.Upload) (int64, error) {
	if !validImportUpload(upload) {
		return 0, ErrBody
	}
	var created bool
	id, err := queueImport(ctx, db, actor, func(tx record.Tx) (ImportRun, error) {
		r, err := ImportRuns.Create(ctx, tx, ImportRuns.CreatorID.Set(actor), ImportRuns.Status.Set("failed"), ImportRuns.Failure.Set("staging"), ImportRuns.ByteSize.Set(upload.Size), ImportRuns.UpdatedAt.Set(time.Now().UnixMicro()))
		created = err == nil
		return r, err
	})
	if err != nil || !created {
		return id, err
	}
	cleanup := func(cause error) (int64, error) {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_, cleanupErr := ImportRuns.Where(ImportRuns.ID.Eq(id)).DeleteAll(cleanupCtx, db)
		return 0, errors.Join(cause, cleanupErr)
	}
	buf := make([]byte, min(upload.Size, partSize))
	for off := int64(0); off < upload.Size; {
		part := buf[:min(upload.Size-off, partSize)]
		if n, readErr := upload.ReadAt(part, off); n != len(part) || readErr != nil && !errors.Is(readErr, io.EOF) {
			if readErr == nil {
				readErr = io.ErrUnexpectedEOF
			}
			return cleanup(readErr)
		}
		err = accounts.Administer(ctx, db, actor, func(tx record.Tx) error {
			if writeErr := writeImportPart(ctx, tx, id, off/partSize, part); writeErr != nil {
				return writeErr
			}
			_, updateErr := ImportRuns.Where(ImportRuns.ID.Eq(id)).UpdateAll(ctx, tx, ImportRuns.UpdatedAt.Set(time.Now().UnixMicro()))
			return updateErr
		})
		if err != nil {
			return cleanup(err)
		}
		off += int64(len(part))
	}
	// Staging is private to this upload. Only publish a redirect after
	// every part is durable, rechecking for a concurrent winner.
	winner, err := queueImport(ctx, db, actor, func(tx record.Tx) (ImportRun, error) {
		return ImportRuns.Update(ctx, tx, id, ImportRuns.Status.Set("pending"), ImportRuns.Failure.Set(""))
	})
	if err != nil || winner != id {
		_, cleanupErr := cleanup(err)
		return winner, cleanupErr
	}
	return winner, nil
}

func RetryImport(ctx context.Context, store events.Store, actor, id int64) (int64, error) {
	return queueImport(ctx, store.DB, actor, func(tx record.Tx) (ImportRun, error) {
		r, err := ImportProgress(ctx, tx, id)
		if err != nil || r.Failure == "" {
			return r, err
		}
		if r.Failure == "staging" {
			return ImportRun{}, ErrBody
		}
		r, err = ImportRuns.Update(ctx, tx, id, ImportRuns.Status.Set("pending"), ImportRuns.Failure.Set(""), ImportRuns.UpdatedAt.Set(time.Now().UnixMicro()))
		if err != nil {
			return ImportRun{}, err
		}
		return r, refreshImports(ctx, store.In(tx).Log())
	})
}

// The queue can redeliver its own job before the application stall timer
// expires. A new attempt fences the previous worker on every write. Other
// jobs, including duplicates for the same import, must still wait.
func claimImport(ctx context.Context, db record.DB, id, jobID int64) (ImportRun, error) {
	return record.Transaction(ctx, db, func(tx record.Tx) (ImportRun, error) {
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

func validImportUpload(upload *storage.Upload) bool {
	return upload != nil && upload.File != nil && upload.Size >= 0 && upload.Size <= MaxImportBytes
}
