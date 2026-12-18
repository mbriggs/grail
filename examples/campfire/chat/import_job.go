package chat

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/imports"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

var errSuperseded = errors.New("import claim expired")

// ImportJobs keeps network requests and archive parsing outside SQLite
// transactions. A late worker cannot write after another claim takes over.
func ImportJobs(db *sql.DB, limit AttachmentLimit) job.Poll {
	return importQueue.Poll(db, func(ctx context.Context, jobID, id int64) error {
		r, err := claimImport(ctx, db, id, jobID)
		if err != nil || r.ID == 0 {
			return err
		}
		cause := r.process(ctx, db, limit)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return r.finish(ctx, db, cause)
	})
}

// ZIP parsing can turn a read failure into a format error, and optional
// assets may be skipped. Stop writes if the stored archive itself fails.
type importSource struct {
	io.ReaderAt
	stop context.CancelCauseFunc
}

func (s importSource) ReadAt(p []byte, off int64) (int, error) {
	n, err := s.ReaderAt.ReadAt(p, off)
	if err != nil && err != io.EOF {
		s.stop(err)
	}
	return n, err
}

func (r ImportRun) process(ctx context.Context, db *sql.DB, limit AttachmentLimit) (err error) {
	ctx, stop := context.WithCancelCause(ctx)
	defer func() {
		if cause := context.Cause(ctx); cause != nil {
			err = cause
		}
		stop(nil)
	}()
	reader := partReader(r.ByteSize, func(index int64) ([]byte, error) {
		part, err := ImportParts.Find(ctx, db, r.ID, index)
		return part.Data, err
	})
	plan, err := imports.Inspect(importSource{reader, stop}, r.ByteSize)
	if err != nil {
		return err
	}
	if err := sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		return r.publish(ctx, tx, ImportRuns.Source.Set(plan.Source), ImportRuns.RoomsTotal.Set(int64(len(plan.Rooms))))
	}); err != nil {
		return err
	}
	return (history{db: db, creator: r.CreatorID, plan: plan, limit: int64(limit), claim: &r}).run(ctx)
}

func (r ImportRun) progress(ctx context.Context, db sqlite.Execer, fields ...record.Assignment[ImportRun]) error {
	now := time.Now()
	owned := ImportRuns.Where(ImportRuns.ID.Eq(r.ID), ImportRuns.Attempt.Eq(r.Attempt), ImportRuns.Status.Eq("processing"),
		ImportRuns.UpdatedAt.Gte(now.Add(-stalledAfter).UnixMicro()))
	n, err := owned.UpdateAll(ctx, db, append(fields, ImportRuns.UpdatedAt.Set(now.UnixMicro()))...)
	if err == nil && n != 1 {
		return errSuperseded
	}
	return err
}

// ImportTopic carries invalidations only. One account-wide topic keeps
// the number of retained cursors independent of the number of imports.
const ImportTopic = "imports"

func (r ImportRun) publish(ctx context.Context, tx *sqlite.Tx, fields ...record.Assignment[ImportRun]) error {
	if err := r.progress(ctx, tx, fields...); err != nil {
		return err
	}
	return refreshImports(ctx, tx)
}

func refreshImports(ctx context.Context, tx *sqlite.Tx) error {
	_, err := (cable.SQLite{DB: tx}).Broadcast(ctx, ImportTopic, []byte("refresh"))
	return err
}

func (r ImportRun) finish(ctx context.Context, db *sql.DB, cause error) error {
	status, reason := "completed", ""
	if cause != nil {
		status = "failed"
		switch {
		case errors.Is(cause, imports.ErrUnreadable):
			reason = "unreadable"
		case errors.Is(cause, imports.ErrTooLarge):
			reason = "too_large"
		default:
			reason = "crashed"
		}
	}
	err := sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		if err := r.publish(ctx, tx, ImportRuns.Status.Set(status), ImportRuns.Failure.Set(reason)); err != nil {
			return err
		}
		if cause == nil {
			if _, err := ImportParts.Where(ImportParts.ImportRunID.Eq(r.ID)).DeleteAll(ctx, tx); err != nil {
				return err
			}
		}
		next, err := ImportRuns.Where(ImportRuns.Status.Eq("pending")).FirstPtr(ctx, tx)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return importQueue.Enqueue(ctx, tx, next.ID)
	})
	if errors.Is(err, errSuperseded) {
		return nil
	}
	if err == nil && reason == "crashed" {
		return cause
	}
	return err
}

func (h history) change(ctx context.Context, fn func(*sqlite.Tx) error) error {
	return accounts.Administer(ctx, h.db, h.creator, func(tx *sqlite.Tx) error {
		if h.claim != nil {
			if err := h.claim.progress(ctx, tx); err != nil {
				return err
			}
		}
		return fn(tx)
	})
}
