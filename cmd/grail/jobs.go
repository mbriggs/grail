package main

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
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
grail jobs:effects
grail jobs:effect-done KEY ATTEMPT
grail jobs:effect-release KEY ATTEMPT --allow-duplicate
grail jobs:release-blocked|jobs:dispatch-all [BATCH_SIZE]
grail jobs:status|jobs:pause|jobs:resume QUEUE
grail jobs:dispatch|jobs:clear-ready QUEUE [BATCH_SIZE]
`

const jobsUsage = commonJobsUsage + `grail jobs:failures QUEUE [AFTER]
grail jobs:retry|jobs:discard QUEUE failure-ID [failure-ID ...]`

// An engine prints and accepts one failure ID format. Require the printed
// prefix so a job ID pasted from a log cannot select an unrelated failure.
type jobEngine struct {
	parse  func(string) (job.FailureID, error)
	format func(job.FailureID) string
	usage  string
}

var postgresJobs = jobEngine{parse: parseFailureID, format: formatFailureID, usage: jobsUsage}

func parseFailureID(s string) (job.FailureID, error) {
	raw, ok := strings.CutPrefix(s, "failure-")
	n, err := strconv.ParseInt(raw, 10, 64)
	id := job.FailureID{ID: n}
	if !ok || err != nil || n <= 0 || formatFailureID(id) != s {
		return job.FailureID{}, fmt.Errorf("invalid failure ID %q (expected failure-N)", s)
	}
	return id, nil
}

func formatFailureID(id job.FailureID) string { return fmt.Sprintf("failure-%d", id.ID) }

func jobs(ctx context.Context, raw string, args []string, out io.Writer) (result error) {
	for _, arg := range args[1:] {
		if arg == "--help" || arg == "-h" {
			_, err := fmt.Fprintln(out, jobsUsage)
			return err
		}
	}
	opts, err := parseJobOptions(args, postgresJobs)
	if err != nil {
		return err
	}
	if raw == "" {
		return errors.New("set DATABASE_URL or PGDATABASE for PostgreSQL jobs")
	}
	if err = announceDatabase(os.Stderr, raw); err != nil {
		return err
	}
	conn, err := connectDatabase(ctx, raw)
	if err != nil {
		return err
	}
	defer closePostgres(ctx, conn, &result)
	db := pg.Wrap(conn)
	return opts.run(ctx, db, out, postgresJobs)
}

func (o jobOptions) run(ctx context.Context, db record.DB, out io.Writer, engine jobEngine) error {
	enc := jsontext.NewEncoder(out, wirejson.Stored())
	if o.op == "jobs:effects" {
		return listEffects(ctx, db, enc, 100)
	}
	if o.queue == "" {
		result, err := o.global(ctx, db)
		if err != nil {
			return err
		}
		return json.MarshalEncode(enc, result)
	}
	return o.forQueue(ctx, db, enc, engine)
}

type jobOptions struct {
	op     string
	queue  string
	ids    []job.FailureID
	after  int64
	before jobadmin.BatchID
	effect jobadmin.Effect
	size   int
}

func parseJobOptions(args []string, engine jobEngine) (jobOptions, error) {
	op, usage := args[0], engine.usage
	o := jobOptions{op: op, size: job.DefaultBatchSize}

	switch op {
	case "jobs:batches":
		err := o.parseBefore(args[1:], usage)
		return o, err
	case "jobs:effect-done", "jobs:effect-release":
		err := o.parseEffect(args[1:], usage)
		return o, err
	case "jobs:release-blocked", "jobs:dispatch-all":
		if len(args) > 2 {
			return o, errors.New(usage)
		}
		if len(args) == 2 {
			err := o.setSize(args[1])
			return o, err
		}
	case "jobs:queues", "jobs:recurring", "jobs:sweep-batches", "jobs:processes", "jobs:prune-processes", "jobs:effects":
		if len(args) != 1 {
			return o, errors.New(usage)
		}
	default:
		if len(args) < 2 || strings.TrimSpace(args[1]) == "" || strings.HasPrefix(args[1], "-") {
			return o, errors.New(usage)
		}
		o.queue = args[1]
		err := o.parseQueue(args[2:], engine)
		return o, err
	}

	return o, nil
}

func (o *jobOptions) parseBefore(args []string, usage string) error {
	if len(args) == 0 {
		return nil
	}
	if len(args) > 1 {
		return errors.New(usage)
	}
	n, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || n < 1 {
		return errors.New("expected a positive batch ID")
	}
	o.before = jobadmin.BatchID(n)
	return nil
}

func (o *jobOptions) parseEffect(args []string, usage string) error {
	if o.op == "jobs:effect-release" {
		if len(args) == 2 {
			return errors.New("a released call can happen a second time. Check with the service first, then add --allow-duplicate")
		}
		if len(args) != 3 || args[2] != "--allow-duplicate" {
			return errors.New(usage)
		}
		args = args[:2]
	}
	if len(args) != 2 || args[0] == "" || args[1] == "" {
		return errors.New(usage)
	}
	o.effect = jobadmin.Effect{Key: args[0], Attempt: args[1]}
	return nil
}

func (o *jobOptions) setSize(s string) error {
	n, err := strconv.ParseInt(s, 10, 32)
	if err != nil || n < 1 {
		return errors.New("expected a positive batch size")
	}
	o.size = int(n)
	return nil
}

func (o *jobOptions) parseQueue(args []string, engine jobEngine) error {
	op, usage := o.op, engine.usage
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
				id, err := engine.parse(args[0])
				o.after = job.Failure{ID: id}.Cursor()
				return err
			}
			return o.setSize(args[0])
		}
	case "jobs:retry", "jobs:discard":
		if len(args) == 0 {
			return errors.New(usage)
		}
		for _, s := range args {
			id, err := engine.parse(s)
			if err != nil {
				return err
			}
			o.ids = append(o.ids, id)
		}
		return nil
	}
	return errors.New(usage)
}

func (o jobOptions) global(ctx context.Context, db record.DB) (any, error) {
	dispatcher := job.Dispatcher{BatchSize: o.size}
	switch o.op {
	case "jobs:processes":
		return jobadmin.Processes(ctx, db)
	case "jobs:prune-processes":
		return jobadmin.PruneProcesses(ctx, db, 50)
	case "jobs:batches":
		return jobadmin.Batches(ctx, db, o.before, 100)
	case "jobs:effect-done":
		return jobadmin.MarkEffectDone(ctx, db, o.effect)
	case "jobs:effect-release":
		return jobadmin.ReleaseEffect(ctx, db, o.effect)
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

func (o jobOptions) forQueue(ctx context.Context, db record.DB, enc *jsontext.Encoder, engine jobEngine) error {
	q := job.Queue[any](o.queue)
	switch o.op {
	case "jobs:failures":
		return listFailures(ctx, db, q, o.after, enc, engine)
	case "jobs:retry", "jobs:discard":
		act := q.Retry
		if o.op == "jobs:discard" {
			act = q.Discard
		}
		n, err := act(ctx, db, o.ids...)
		if err != nil {
			return err
		}
		return json.MarshalEncode(enc, n)
	case "jobs:dispatch":
		n, err := q.DispatchNext(ctx, db, o.size)
		if err != nil {
			return err
		}
		return json.MarshalEncode(enc, n)
	case "jobs:clear-ready":
		n, err := q.ClearReadyInBatches(ctx, db, o.size)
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
	return errors.New(engine.usage)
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

func listEffects(ctx context.Context, db record.DB, enc *jsontext.Encoder, size int) error {
	var last jobadmin.Effect
	for {
		page, err := jobadmin.OpenEffects(ctx, db, last, size)
		if err != nil {
			return err
		}
		for _, last = range page {
			if err := json.MarshalEncode(enc, last); err != nil {
				return err
			}
		}
		if len(page) < size {
			return nil
		}
	}
}

func listFailures(ctx context.Context, db record.DB, q job.Queue[any], after int64, enc *jsontext.Encoder, engine jobEngine) error {
	page, err := q.Failures(ctx, db, after, 100)
	if err != nil {
		return err
	}
	for _, f := range page {
		row := struct {
			job.Failure
			ID string
		}{Failure: f, ID: engine.format(f.ID)}
		if err := json.MarshalEncode(enc, row); err != nil {
			return err
		}
	}
	return nil
}
