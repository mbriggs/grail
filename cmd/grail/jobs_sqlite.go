package main

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/internal/wirejson"

	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record/sqlite"
)

const sqliteJobsUsage = `SQLite jobs (GRAIL_SQLITE_PATH)
grail jobs:queues|jobs:recurring|jobs:sweep-batches
grail jobs:processes|jobs:prune-processes
grail jobs:batches [BEFORE_ID]
grail jobs:status|jobs:pause|jobs:resume QUEUE
grail jobs:release-blocked|jobs:dispatch-all [BATCH_SIZE]
grail jobs:dispatch|jobs:clear-ready QUEUE [BATCH_SIZE]
grail jobs:failures QUEUE [failure-JOB-GENERATION]
grail jobs:retry|jobs:discard QUEUE failure-JOB-GENERATION [...]`

func sqliteJobDB(path, op string) (*sql.DB, error) {
	switch op {
	case "jobs:processes", "jobs:queues", "jobs:recurring", "jobs:batches", "jobs:status", "jobs:failures":
		return sqlitefile.OpenExisting(path, true)
	default:
		return sqlitefile.OpenExisting(path, false)
	}
}

func sqliteJobs(ctx context.Context, path string, args []string, out io.Writer) (result error) {
	for _, arg := range args[1:] {
		if arg == "--help" || arg == "-h" {
			_, err := fmt.Fprintln(out, sqliteJobsUsage)
			return err
		}
	}
	op := args[0]
	db, err := sqliteJobDB(path, op)
	if err != nil {
		return err
	}
	defer closeResource(db, &result)
	enc := jsontext.NewEncoder(out, wirejson.Stored())
	switch op {
	case "jobs:prune-processes", "jobs:batches", "jobs:sweep-batches", "jobs:dispatch", "jobs:dispatch-all", "jobs:release-blocked":
		return sqliteMaintenance(ctx, db, args, enc)
	}
	if (op == "jobs:processes" || op == "jobs:queues" || op == "jobs:recurring") && len(args) == 1 {
		return listSQLiteJobs(ctx, db, op, enc)
	}
	return sqliteJobAction(ctx, db, args, enc)
}

func sqliteJobAction(ctx context.Context, db *sql.DB, args []string, enc *jsontext.Encoder) error {
	op := args[0]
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
		n, err := q.ClearReadyInBatches(ctx, db, opts.size)
		return clearedCount(enc, n, err)
	case "jobs:status", "jobs:pause", "jobs:resume":
		if len(args) != 2 {
			return errors.New(sqliteJobsUsage)
		}
		return sqliteQueueCommand(ctx, db, q, op, enc)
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
	return sqliteFailureCommand(ctx, db, q, op, args[2:], enc)
}

func sqliteQueueCommand(ctx context.Context, db *sql.DB, q sqlitejob.Queue[any], op string, enc *jsontext.Encoder) error {
	if op == "jobs:status" {
		stats, err := q.Stats(ctx, db)
		if err != nil {
			return err
		}
		return encodeStats(enc, stats)
	}
	if op == "jobs:pause" {
		return q.Pause(ctx, db)
	}
	return q.Resume(ctx, db)
}

func sqliteFailureCommand(ctx context.Context, db *sql.DB, q sqlitejob.Queue[any], op string, args []string, enc *jsontext.Encoder) error {
	var ids []jobadmin.SQLiteFailureID
	for _, raw := range args {
		var id jobadmin.SQLiteFailureID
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
		return listSQLiteFailures(ctx, db, q, after, enc)
	}
	return resolveSQLiteFailures(ctx, db, q, op, ids, enc)
}

func listSQLiteFailures(ctx context.Context, db *sql.DB, q sqlitejob.Queue[any], after int64, enc *jsontext.Encoder) error {
	page, err := q.Failures(ctx, db, after, 100)
	if err != nil {
		return err
	}
	for _, f := range page {
		if err := json.MarshalEncode(enc, struct {
			ID string
			jobadmin.SQLiteFailure
		}{sqliteFailureID(f.FailureID), f}); err != nil {
			return err
		}
	}
	return nil
}

func resolveSQLiteFailures(ctx context.Context, db *sql.DB, q sqlitejob.Queue[any], op string, ids []jobadmin.SQLiteFailureID, enc *jsontext.Encoder) error {
	act := q.Retry
	if op == "jobs:discard" {
		act = q.Discard
	}
	n, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
		count := 0
		for _, id := range ids {
			changed, err := act(ctx, tx, id)
			if err != nil {
				return 0, err
			}
			if changed {
				count++
			}
		}
		return count, nil
	})
	if err != nil {
		return err
	}
	return json.MarshalEncode(enc, n)
}

func sqliteFailureID(id jobadmin.SQLiteFailureID) string {
	return fmt.Sprintf("failure-%d-%d", id.JobID, id.Generation)
}

func listSQLiteJobs(ctx context.Context, db *sql.DB, op string, enc *jsontext.Encoder) error {
	if op == "jobs:processes" {
		rows, err := jobadmin.SQLiteProcesses(ctx, db)
		if err != nil {
			return err
		}
		return json.MarshalEncode(enc, rows)
	}
	if op == "jobs:recurring" {
		tasks, err := jobadmin.SQLiteRecurringTasks(ctx, db)
		if err != nil {
			return err
		}
		return json.MarshalEncode(enc, tasks)
	}
	names, err := jobadmin.SQLiteQueues(ctx, db)
	if err != nil {
		return err
	}
	return json.MarshalEncode(enc, names)
}

func sqliteMaintenance(ctx context.Context, db *sql.DB, args []string, enc *jsontext.Encoder) error {
	opts, err := parseJobOptions(args)
	if err != nil {
		return err
	}
	if args[0] == "jobs:batches" {
		page, batchesErr := jobadmin.SQLiteBatches(ctx, db, opts.before, 100)
		if batchesErr != nil {
			return batchesErr
		}
		return json.MarshalEncode(enc, page)
	}
	var n int64
	switch args[0] {
	case "jobs:prune-processes":
		n, err = jobadmin.SQLitePruneProcesses(ctx, db, 50)
	case "jobs:dispatch":
		var count int
		count, err = sqlitejob.Queue[any](opts.queue).DispatchNext(ctx, db, opts.size)
		n = int64(count)
	case "jobs:dispatch-all":
		var count int
		count, err = (sqlitejob.Dispatcher{BatchSize: opts.size}).DispatchNext(ctx, db)
		n = int64(count)
	case "jobs:release-blocked":
		n, err = (sqlitejob.Dispatcher{BatchSize: opts.size}).SweepBlocked(ctx, db)
	default:
		n, err = (sqlitejob.Dispatcher{BatchSize: opts.size}).SweepBatches(ctx, db)
	}
	if err != nil {
		return err
	}
	return json.MarshalEncode(enc, n)
}
