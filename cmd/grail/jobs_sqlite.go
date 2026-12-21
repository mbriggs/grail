package main

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"

	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/internal/wirejson"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

const sqliteJobsUsage = `SQLite jobs (GRAIL_SQLITE_PATH)
` + commonJobsUsage + `grail jobs:failures QUEUE [failure-JOB-GENERATION]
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
	opts, err := parseJobOptions(args, sqliteJobsUsage, parseSQLiteFailureID)
	if err != nil {
		return err
	}
	pool, err := sqliteJobDB(path, op)
	if err != nil {
		return err
	}
	defer closeResource(pool, &result)
	db := sqlite.Wrap(pool)
	enc := jsontext.NewEncoder(out, wirejson.Stored())
	if opts.queue == "" {
		return opts.global(ctx, db, enc, op, sqlitejob.Dispatcher{BatchSize: opts.size})
	}
	q := sqlitejob.Queue[any](opts.queue)
	switch op {
	case "jobs:failures":
		return listSQLiteFailures(ctx, db, q, opts.after.JobID, enc)
	case "jobs:retry", "jobs:discard":
		return resolveSQLiteFailures(ctx, db, q, op, opts.ids, enc)
	}
	return opts.forQueue(ctx, db, enc, op, q)
}

func parseSQLiteFailureID(raw string) (sqlitejob.FailureID, error) {
	var id sqlitejob.FailureID
	if _, err := fmt.Sscanf(raw, "failure-%d-%d", &id.JobID, &id.Generation); err != nil || id.JobID <= 0 || id.Generation <= 0 || sqliteFailureID(id) != raw {
		return sqlitejob.FailureID{}, fmt.Errorf("invalid SQLite failure ID %q (expected failure-JOB-GENERATION)", raw)
	}
	return id, nil
}

func listSQLiteFailures(ctx context.Context, db record.DB, q sqlitejob.Queue[any], after int64, enc *jsontext.Encoder) error {
	page, err := q.Failures(ctx, db, after, 100)
	if err != nil {
		return err
	}
	for _, f := range page {
		if err := json.MarshalEncode(enc, struct {
			ID string
			sqlitejob.Failure
		}{sqliteFailureID(f.FailureID), f}); err != nil {
			return err
		}
	}
	return nil
}

func resolveSQLiteFailures(ctx context.Context, db record.DB, q sqlitejob.Queue[any], op string, ids []sqlitejob.FailureID, enc *jsontext.Encoder) error {
	act := q.Retry
	if op == "jobs:discard" {
		act = q.Discard
	}
	n, err := record.Transaction(ctx, db, func(tx record.Tx) (int, error) {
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

func sqliteFailureID(id sqlitejob.FailureID) string {
	return fmt.Sprintf("failure-%d-%d", id.JobID, id.Generation)
}
