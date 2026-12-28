package main

import (
	"context"
	"database/sql"
	"fmt"
	"io"

	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

const sqliteJobsUsage = `SQLite jobs (GRAIL_SQLITE_PATH)
` + commonJobsUsage + `grail jobs:failures QUEUE [failure-JOB-GENERATION]
grail jobs:retry|jobs:discard QUEUE failure-JOB-GENERATION [...]`

func sqliteJobDB(path, op string) (*sql.DB, error) {
	switch op {
	case "jobs:processes", "jobs:queues", "jobs:recurring", "jobs:batches", "jobs:effects", "jobs:status", "jobs:failures":
		return sqlitefile.OpenExisting(path, true)
	default:
		return sqlitefile.OpenExisting(path, false)
	}
}

func runSQLiteJobs(ctx context.Context, path string, args []string, out io.Writer) (result error) {
	for _, arg := range args[1:] {
		if arg == "--help" || arg == "-h" {
			_, err := fmt.Fprintln(out, sqliteJobsUsage)
			return err
		}
	}
	op := args[0]
	opts, err := parseJobOptions(args, sqliteJobs)
	if err != nil {
		return err
	}
	pool, err := sqliteJobDB(path, op)
	if err != nil {
		return err
	}
	defer closeResource(pool, &result)
	return opts.run(ctx, sqlite.Wrap(pool), out, sqliteJobs)
}

var sqliteJobs = jobEngine{parse: parseSQLiteFailureID, format: sqliteFailureID, usage: sqliteJobsUsage}

func parseSQLiteFailureID(raw string) (job.FailureID, error) {
	var id job.FailureID
	if _, err := fmt.Sscanf(raw, "failure-%d-%d", &id.JobID, &id.Generation); err != nil || id.JobID <= 0 || id.Generation <= 0 || sqliteFailureID(id) != raw {
		return job.FailureID{}, fmt.Errorf("invalid SQLite failure ID %q (expected failure-JOB-GENERATION)", raw)
	}
	return id, nil
}

func sqliteFailureID(id job.FailureID) string {
	return fmt.Sprintf("failure-%d-%d", id.JobID, id.Generation)
}
