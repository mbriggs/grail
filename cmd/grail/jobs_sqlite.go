package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/job/sqlite"
)

const sqliteJobsUsage = `SQLite jobs (GRAIL_SQLITE_PATH)
grail jobs:queues|jobs:recurring|jobs:sweep-batches
grail jobs:batches [BEFORE_ID]
grail jobs:status|jobs:pause|jobs:resume QUEUE
grail jobs:clear-ready QUEUE [BATCH_SIZE]
grail jobs:failures QUEUE [failure-JOB-GENERATION]
grail jobs:retry|jobs:discard QUEUE failure-JOB-GENERATION [...]`

func sqliteJobs(ctx context.Context, path string, args []string, out io.Writer) error {
	for _, arg := range args[1:] {
		if arg == "--help" || arg == "-h" {
			_, err := fmt.Fprintln(out, sqliteJobsUsage)
			return err
		}
	}
	op := args[0]
	enc := json.NewEncoder(out)
	if op == "jobs:batches" || op == "jobs:sweep-batches" {
		return sqliteBatchCommand(ctx, path, args, enc)
	}
	if (op == "jobs:queues" || op == "jobs:recurring") && len(args) == 1 {
		return listSQLiteJobs(ctx, path, op, enc)
	}
	if len(args) < 2 || strings.TrimSpace(args[1]) == "" || strings.HasPrefix(args[1], "-") {
		return errors.New(sqliteJobsUsage)
	}
	q := sqlitejob.Queue[any](args[1])
	switch op {
	case "jobs:clear-ready":
		opts, err := parseJobOptions(args)
		if err != nil {
			return err
		}
		db, err := sqlitefile.OpenExisting(path)
		if err != nil {
			return err
		}
		defer db.Close()
		n, err := q.ClearReadyInBatches(ctx, db, opts.size)
		return clearedCount(enc, n, err)
	case "jobs:status", "jobs:pause", "jobs:resume":
		if len(args) != 2 {
			return errors.New(sqliteJobsUsage)
		}
		return sqliteQueueCommand(ctx, path, q, op, enc)
	case "jobs:failures":
		if len(args) > 3 {
			return errors.New(sqliteJobsUsage)
		}
	case "jobs:retry", "jobs:discard":
		if len(args) < 3 {
			return errors.New(sqliteJobsUsage)
		}
	default:
		return errors.New(sqliteJobsUsage)
	}
	return sqliteFailureCommand(ctx, path, q, op, args[2:], enc)
}

func sqliteQueueCommand(ctx context.Context, path string, q sqlitejob.Queue[any], op string, enc *json.Encoder) error {
	if op == "jobs:status" {
		db, err := sqlitefile.Open(path, true)
		if err != nil {
			return err
		}
		defer db.Close()
		stats, err := q.Stats(ctx, db)
		if err != nil {
			return err
		}
		return encodeStats(enc, stats)
	}
	db, err := sqlitefile.OpenExisting(path)
	if err != nil {
		return err
	}
	defer db.Close()
	if op == "jobs:pause" {
		return q.Pause(ctx, db)
	}
	return q.Resume(ctx, db)
}

func sqliteFailureCommand(ctx context.Context, path string, q sqlitejob.Queue[any], op string, args []string, enc *json.Encoder) error {
	var ids []sqlitejob.FailureID
	for _, raw := range args {
		var id sqlitejob.FailureID
		if _, err := fmt.Sscanf(raw, "failure-%d-%d", &id.JobID, &id.Generation); err != nil || id.JobID <= 0 || id.Generation <= 0 || sqliteFailureID(id) != raw {
			return fmt.Errorf("invalid SQLite failure ID %q (expected failure-JOB-GENERATION)", raw)
		}
		ids = append(ids, id)
	}
	if op == "jobs:failures" {
		var after int64
		if len(ids) > 0 {
			after = ids[0].JobID
		}
		return listSQLiteFailures(ctx, path, q, after, enc)
	}
	return resolveSQLiteFailures(ctx, path, q, op, ids, enc)
}

func listSQLiteFailures(ctx context.Context, path string, q sqlitejob.Queue[any], after int64, enc *json.Encoder) error {
	db, err := sqlitefile.Open(path, true)
	if err != nil {
		return err
	}
	defer db.Close()
	page, err := q.Failures(ctx, db, after, 100)
	if err != nil {
		return err
	}
	for _, f := range page {
		if err := enc.Encode(struct {
			ID string
			sqlitejob.Failure
		}{sqliteFailureID(f.FailureID), f}); err != nil {
			return err
		}
	}
	return nil
}

func resolveSQLiteFailures(ctx context.Context, path string, q sqlitejob.Queue[any], op string, ids []sqlitejob.FailureID, enc *json.Encoder) error {
	act := q.Retry
	if op == "jobs:discard" {
		act = q.Discard
	}
	db, err := sqlitefile.OpenExisting(path)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	n := 0
	for _, id := range ids {
		changed, err := act(ctx, tx, id)
		if err != nil {
			return err
		}
		if changed {
			n++
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return enc.Encode(n)
}

func sqliteFailureID(id sqlitejob.FailureID) string {
	return fmt.Sprintf("failure-%d-%d", id.JobID, id.Generation)
}

func listSQLiteJobs(ctx context.Context, path, op string, enc *json.Encoder) error {
	db, err := sqlitefile.Open(path, true)
	if err != nil {
		return err
	}
	defer db.Close()
	if op == "jobs:recurring" {
		tasks, err := sqlitejob.RecurringTasks(ctx, db)
		if err != nil {
			return err
		}
		return enc.Encode(tasks)
	}
	names, err := sqlitejob.Queues(ctx, db)
	if err != nil {
		return err
	}
	return enc.Encode(names)
}

func sqliteBatchCommand(ctx context.Context, path string, args []string, enc *json.Encoder) error {
	opts, err := parseJobOptions(args)
	if err != nil {
		return err
	}
	if args[0] == "jobs:batches" {
		db, err := sqlitefile.Open(path, true)
		if err != nil {
			return err
		}
		defer db.Close()
		page, err := sqlitejob.Batches(ctx, db, opts.before, 100)
		if err != nil {
			return err
		}
		return enc.Encode(page)
	}
	db, err := sqlitefile.OpenExisting(path)
	if err != nil {
		return err
	}
	defer db.Close()
	n, err := sqlitejob.SweepBatches(ctx, db, opts.size)
	if err != nil {
		return err
	}
	return enc.Encode(n)
}
