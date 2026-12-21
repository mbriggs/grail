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
	"github.com/mbriggs/grail/report"
)

var errSuperseded = errors.New("import claim expired")

// ImportJobs keeps network requests and archive parsing outside SQLite
// transactions. A late worker cannot write after another claim takes over.
func ImportJobs(db *sql.DB, limit AttachmentLimit) (job.Poll, error) {
	return importQueue.Handle(func(ctx context.Context, jobID, id int64) error {
		r, err := claimImport(ctx, db, id, jobID)
		if err != nil || r.ID == 0 {
			return err
		}
		cause := r.process(ctx, db, limit)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return r.finish(ctx, db, cause)
	}).Poll(db)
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
		part, findErr := ImportParts.Find(ctx, sqlite.Wrap(db), r.ID, index)
		return part.Data, findErr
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

func (r ImportRun) progress(ctx context.Context, db record.DB, fields ...record.Assignment[ImportRun]) error {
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
	// A superseded write is harmless only if its rollback succeeded.
	var reason string
	switch {
	case report.IsOnly(cause, errSuperseded):
		return nil
	case report.IsOnly(cause, imports.ErrUnreadable):
		reason = "unreadable"
	case report.IsOnly(cause, imports.ErrTooLarge):
		reason = "too_large"
	case cause != nil:
		reason = "crashed"
	}
	err := r.recordOutcome(ctx, db, reason)
	if report.IsOnly(err, errSuperseded) {
		err = nil
	}
	if reason == "crashed" {
		if err != nil {
			return errors.Join(cause, err)
		}
		return cause
	}
	return err
}

func (r ImportRun) recordOutcome(ctx context.Context, db *sql.DB, reason string) error {
	status := "completed"
	if reason != "" {
		status = "failed"
	}
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		if err := r.publish(ctx, tx, ImportRuns.Status.Set(status), ImportRuns.Failure.Set(reason)); err != nil {
			return err
		}
		if status == "completed" {
			if _, err := ImportParts.Where(ImportParts.ImportRunID.Eq(r.ID)).DeleteAll(ctx, tx); err != nil {
				return err
			}
		}
		next, err := ImportRuns.Where(ImportRuns.Status.Eq("pending")).First(ctx, tx)
		if report.IsOnly(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return importQueue.Enqueue(ctx, tx, next.ID)
	})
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
