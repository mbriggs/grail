package main

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/wirejson"
	"github.com/mbriggs/grail/job"
)

const jobsUsage = `grail jobs:queues|jobs:recurring|jobs:sweep-batches
grail jobs:processes|jobs:prune-processes
grail jobs:batches [BEFORE_ID]
grail jobs:release-blocked|jobs:dispatch-all [BATCH_SIZE]
grail jobs:status|jobs:pause|jobs:resume QUEUE
grail jobs:dispatch|jobs:clear-ready QUEUE [BATCH_SIZE]
grail jobs:failures QUEUE [AFTER]
grail jobs:retry|jobs:discard QUEUE failure-ID [failure-ID ...]`

// Require the printed prefix so a job ID pasted from a log cannot be
// interpreted as an unrelated failed execution ID.
func failureID(s string) (job.FailureID, error) {
	raw, ok := strings.CutPrefix(s, "failure-")
	n, err := strconv.ParseInt(raw, 10, 64)
	if !ok || err != nil || n <= 0 || strconv.FormatInt(n, 10) != raw {
		return 0, fmt.Errorf("invalid failure ID %q (expected failure-N)", s)
	}
	return job.FailureID(n), nil
}

func jobs(ctx context.Context, raw string, args []string, out io.Writer) error {
	op := args[0]
	for _, arg := range args[1:] {
		if arg == "--help" || arg == "-h" {
			_, err := fmt.Fprintln(out, jobsUsage)
			return err
		}
	}
	opts, err := parseJobOptions(args)
	if err != nil {
		return err
	}
	if raw == "" {
		return errors.New("set DATABASE_URL for PostgreSQL jobs")
	}
	db, err := pgx.Connect(ctx, raw)
	if err != nil {
		return err
	}
	defer db.Close(context.Background())
	enc := jsontext.NewEncoder(out, wirejson.Stored())
	if opts.queue == "" {
		return opts.global(ctx, db, enc, op)
	}
	return opts.forQueue(ctx, db, enc, op)
}

type jobOptions struct {
	queue  string
	ids    []job.FailureID
	after  job.FailureID
	before job.BatchID
	size   int
}

func parseJobOptions(args []string) (jobOptions, error) {
	o := jobOptions{size: job.DefaultBatchSize}
	op := args[0]

	switch op {
	case "jobs:batches":
		if len(args) > 2 {
			return o, errors.New(jobsUsage)
		}
		if len(args) == 1 {
			return o, nil
		}
		n, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil || n < 1 {
			return o, errors.New("expected a positive batch ID")
		}
		o.before = job.BatchID(n)
	case "jobs:release-blocked", "jobs:dispatch-all":
		if len(args) > 2 {
			return o, errors.New(jobsUsage)
		}
		if len(args) == 2 {
			err := o.setSize(args[1])
			return o, err
		}
	case "jobs:queues", "jobs:recurring", "jobs:sweep-batches", "jobs:processes", "jobs:prune-processes":
		if len(args) != 1 {
			return o, errors.New(jobsUsage)
		}
	default:
		if len(args) < 2 || strings.TrimSpace(args[1]) == "" || strings.HasPrefix(args[1], "-") {
			return o, errors.New(jobsUsage)
		}
		o.queue = args[1]
		err := o.parseQueue(op, args[2:])
		return o, err
	}

	return o, nil
}

func (o *jobOptions) setSize(s string) error {
	n, err := strconv.ParseInt(s, 10, 32)
	if err != nil || n < 1 {
		return errors.New("expected a positive batch size")
	}
	o.size = int(n)
	return nil
}
func (o *jobOptions) parseQueue(op string, args []string) error {
	switch op {
	case "jobs:pause", "jobs:resume", "jobs:status":
		if len(args) == 0 {
			return nil
		}
	case "jobs:dispatch", "jobs:clear-ready", "jobs:failures":
		if len(args) == 0 {
			return nil
		}
		if len(args) == 1 {
			if op == "jobs:failures" {
				id, err := failureID(args[0])
				o.after = id
				return err
			}
			return o.setSize(args[0])
		}
	case "jobs:retry", "jobs:discard":
		if len(args) == 0 {
			return errors.New(jobsUsage)
		}
		for _, s := range args {
			id, err := failureID(s)
			if err != nil {
				return err
			}
			o.ids = append(o.ids, id)
		}
		return nil
	}
	return errors.New(jobsUsage)
}

func (o jobOptions) global(ctx context.Context, db *pgx.Conn, enc *jsontext.Encoder, op string) error {
	before, size := o.before, o.size
	if op == "jobs:processes" {
		rows, err := job.Processes(ctx, db)
		if err != nil {
			return err
		}
		return json.MarshalEncode(enc, rows)
	}
	if op == "jobs:prune-processes" {
		n, err := job.PruneProcesses(ctx, db, 50)
		if err != nil {
			return err
		}
		return json.MarshalEncode(enc, n)
	}
	if op == "jobs:batches" {
		page, err := job.Batches(ctx, db, before, 100)
		if err != nil {
			return err
		}
		return json.MarshalEncode(enc, page)
	}
	if op == "jobs:dispatch-all" {
		n, err := (job.Dispatcher{BatchSize: size}).DispatchNext(ctx, db)
		if err != nil {
			return err
		}
		return json.MarshalEncode(enc, n)
	}
	if op == "jobs:release-blocked" {
		n, err := job.SweepBlocked(ctx, db, size)
		if err != nil {
			return err
		}
		return json.MarshalEncode(enc, n)
	}
	if op == "jobs:sweep-batches" {
		n, err := job.SweepBatches(ctx, db, size)
		if err != nil {
			return err
		}
		return json.MarshalEncode(enc, n)
	}
	if op == "jobs:recurring" {
		tasks, err := job.RecurringTasks(ctx, db)
		if err != nil {
			return err
		}
		return json.MarshalEncode(enc, tasks)
	}
	if op == "jobs:queues" {
		names, err := job.Queues(ctx, db)
		if err != nil {
			return err
		}
		return json.MarshalEncode(enc, names)
	}
	return errors.New(jobsUsage)
}
func (o jobOptions) forQueue(ctx context.Context, db *pgx.Conn, enc *jsontext.Encoder, op string) error {
	size, after, ids := o.size, o.after, o.ids
	q := job.Admin(o.queue)
	switch op {
	case "jobs:dispatch":
		n, err := q.DispatchNext(ctx, db, size)
		if err != nil {
			return err
		}
		return json.MarshalEncode(enc, n)
	case "jobs:clear-ready":
		n, err := q.ClearReadyInBatches(ctx, db, size)
		return clearedCount(enc, n, err)
	case "jobs:pause":
		return q.Pause(ctx, db)
	case "jobs:resume":
		return q.Resume(ctx, db)
	case "jobs:status":
		stats, err := q.Stats(ctx, db)
		if err != nil {
			return err
		}
		return encodeStats(enc, stats)
	case "jobs:failures":
		page, err := q.Failures(ctx, db, after, 100)
		if err != nil {
			return err
		}
		for _, f := range page {
			row := struct {
				ID string
				job.Failure
			}{fmt.Sprintf("failure-%d", f.ID), f}
			if err := json.MarshalEncode(enc, row); err != nil {
				return err
			}
		}
		return nil
	case "jobs:retry", "jobs:discard":
		act := q.Retry
		if op == "jobs:discard" {
			act = q.Discard
		}
		n, err := act(ctx, db, ids...)
		if err != nil {
			return err
		}
		return json.MarshalEncode(enc, n)
	}
	return errors.New(jobsUsage)
}

func encodeStats(enc *jsontext.Encoder, stats job.Stats) error {
	return json.MarshalEncode(enc, struct {
		job.Stats
		HumanLatency string
	}{stats, stats.HumanLatency()})
}

func clearedCount(enc *jsontext.Encoder, n int64, err error) error {
	if err != nil {
		return fmt.Errorf("cleared %d jobs before failure: %w", n, err)
	}
	return json.MarshalEncode(enc, n)
}
