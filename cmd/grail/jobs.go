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

	"github.com/mbriggs/grail/internal/wirejson"
	"github.com/mbriggs/grail/job"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

const commonJobsUsage = `grail jobs:queues|jobs:recurring|jobs:sweep-batches
grail jobs:processes|jobs:prune-processes
grail jobs:batches [BEFORE_ID]
grail jobs:release-blocked|jobs:dispatch-all [BATCH_SIZE]
grail jobs:status|jobs:pause|jobs:resume QUEUE
grail jobs:dispatch|jobs:clear-ready QUEUE [BATCH_SIZE]
`

const jobsUsage = commonJobsUsage + `grail jobs:failures QUEUE [AFTER]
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

func jobs(ctx context.Context, raw string, args []string, out io.Writer) (result error) {
	op := args[0]
	for _, arg := range args[1:] {
		if arg == "--help" || arg == "-h" {
			_, err := fmt.Fprintln(out, jobsUsage)
			return err
		}
	}
	opts, err := parseJobOptions(args, jobsUsage, failureID)
	if err != nil {
		return err
	}
	if raw == "" {
		return errors.New("set DATABASE_URL for PostgreSQL jobs")
	}
	conn, err := connectDatabase(ctx, raw)
	if err != nil {
		return err
	}
	defer closePostgres(ctx, conn, &result)
	db := pg.Wrap(conn)
	enc := jsontext.NewEncoder(out, wirejson.Stored())
	if opts.queue == "" {
		return opts.global(ctx, db, enc, op, job.Dispatcher{BatchSize: opts.size})
	}
	q := job.Queue[any](opts.queue)
	switch op {
	case "jobs:failures":
		return listPostgresFailures(ctx, db, q, opts.after, enc)
	case "jobs:retry", "jobs:discard":
		act := q.Retry
		if op == "jobs:discard" {
			act = q.Discard
		}
		n, err := act(ctx, db, opts.ids...)
		if err != nil {
			return err
		}
		return json.MarshalEncode(enc, n)
	}
	return opts.forQueue(ctx, db, enc, op, q)
}

type jobOptions[ID any] struct {
	after  ID
	queue  string
	ids    []ID
	before jobadmin.BatchID
	size   int
}

func parseJobOptions[ID any](args []string, usage string, parseID func(string) (ID, error)) (jobOptions[ID], error) {
	o := jobOptions[ID]{size: job.DefaultBatchSize}
	op := args[0]

	switch op {
	case "jobs:batches":
		if len(args) > 2 {
			return o, errors.New(usage)
		}
		if len(args) == 1 {
			return o, nil
		}
		n, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil || n < 1 {
			return o, errors.New("expected a positive batch ID")
		}
		o.before = jobadmin.BatchID(n)
	case "jobs:release-blocked", "jobs:dispatch-all":
		if len(args) > 2 {
			return o, errors.New(usage)
		}
		if len(args) == 2 {
			err := o.setSize(args[1])
			return o, err
		}
	case "jobs:queues", "jobs:recurring", "jobs:sweep-batches", "jobs:processes", "jobs:prune-processes":
		if len(args) != 1 {
			return o, errors.New(usage)
		}
	default:
		if len(args) < 2 || strings.TrimSpace(args[1]) == "" || strings.HasPrefix(args[1], "-") {
			return o, errors.New(usage)
		}
		o.queue = args[1]
		err := o.parseQueue(op, args[2:], usage, parseID)
		return o, err
	}

	return o, nil
}

func (o *jobOptions[ID]) setSize(s string) error {
	n, err := strconv.ParseInt(s, 10, 32)
	if err != nil || n < 1 {
		return errors.New("expected a positive batch size")
	}
	o.size = int(n)
	return nil
}

func (o *jobOptions[ID]) parseQueue(op string, args []string, usage string, parseID func(string) (ID, error)) error {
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
				id, err := parseID(args[0])
				o.after = id
				return err
			}
			return o.setSize(args[0])
		}
	case "jobs:retry", "jobs:discard":
		if len(args) == 0 {
			return errors.New(usage)
		}
		for _, s := range args {
			id, err := parseID(s)
			if err != nil {
				return err
			}
			o.ids = append(o.ids, id)
		}
		return nil
	}
	return errors.New(usage)
}

type jobsDispatcher interface {
	DispatchNext(context.Context, record.DB) (int, error)
	SweepBlocked(context.Context, record.DB) (int64, error)
	SweepBatches(context.Context, record.DB) (int64, error)
}

type jobsQueue interface {
	DispatchNext(context.Context, record.DB, int) (int, error)
	ClearReadyInBatches(context.Context, record.DB, int) (int64, error)
	Pause(context.Context, record.DB) error
	Resume(context.Context, record.DB) error
	Stats(context.Context, record.DB) (job.Stats, error)
}

func (o jobOptions[ID]) global(ctx context.Context, db record.DB, enc *jsontext.Encoder, op string, dispatcher jobsDispatcher) error {
	result, err := o.globalResult(ctx, db, op, dispatcher)
	if err != nil {
		return err
	}
	return json.MarshalEncode(enc, result)
}

func (o jobOptions[ID]) globalResult(ctx context.Context, db record.DB, op string, dispatcher jobsDispatcher) (any, error) {
	before := o.before
	switch op {
	case "jobs:processes":
		return jobadmin.Processes(ctx, db)
	case "jobs:prune-processes":
		return jobadmin.PruneProcesses(ctx, db, 50)
	case "jobs:batches":
		return jobadmin.Batches(ctx, db, before, 100)
	case "jobs:dispatch-all":
		return dispatcher.DispatchNext(ctx, db)
	case "jobs:release-blocked":
		return dispatcher.SweepBlocked(ctx, db)
	case "jobs:sweep-batches":
		return dispatcher.SweepBatches(ctx, db)
	case "jobs:recurring":
		return jobadmin.RecurringTasks(ctx, db)
	case "jobs:queues":
		return jobadmin.Queues(ctx, db)
	default:
		return nil, errors.New(jobsUsage)
	}
}

func (o jobOptions[ID]) forQueue(ctx context.Context, db record.DB, enc *jsontext.Encoder, op string, q jobsQueue) error {
	size := o.size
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
	}
	return errors.New(jobsUsage)
}

func encodeStats(enc *jsontext.Encoder, stats job.Stats) error {
	return json.MarshalEncode(enc, struct {
		HumanLatency string
		job.Stats
	}{stats.HumanLatency(), stats})
}

func clearedCount(enc *jsontext.Encoder, n int64, err error) error {
	if err != nil {
		return fmt.Errorf("cleared %d jobs before failure: %w", n, err)
	}
	return json.MarshalEncode(enc, n)
}

func listPostgresFailures(ctx context.Context, db record.DB, q job.Queue[any], after job.FailureID, enc *jsontext.Encoder) error {
	page, err := q.Failures(ctx, db, after, 100)
	if err != nil {
		return err
	}
	for _, f := range page {
		row := struct {
			job.Failure
			ID string
		}{Failure: f, ID: fmt.Sprintf("failure-%d", f.ID)}
		if err := json.MarshalEncode(enc, row); err != nil {
			return err
		}
	}
	return nil
}
