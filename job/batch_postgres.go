package job

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/wirejson"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func batchError(err error) error {
	var pg interface{ SQLState() string }
	if errors.As(err, &pg) && pg.SQLState() == "GB001" {
		return errors.Join(ErrBatchFinished, err)
	}
	return err
}

// BatchCallback configures an independent job. A zero Queue omits the callback.
type BatchCallback struct {
	Queue           Queue[BatchResult]
	Priority        int32
	At              time.Time   `json:",omitzero"`
	Concurrency     Concurrency `json:"-"`
	RequireProducer bool        `json:",omitzero"`
	arguments       *jsontext.Value
}

// Callback snapshots arguments when the callback is configured. The callback
// is independent of the batch it reports on and cannot join another batch.
func Callback[T any](q Queue[BatchNotification[T]], args T, opts Options) (BatchCallback, error) {
	if q == "" || opts.Batch != 0 {
		return BatchCallback{}, errors.New("job: callback requires a queue and no batch membership")
	}
	if opts.StartWithin != 0 {
		return BatchCallback{}, errCallbackLimit
	}
	if err := opts.Concurrency.checkCallback(); err != nil {
		return BatchCallback{}, err
	}
	if !jobrun.ValidQueue(string(q)) {
		return BatchCallback{}, fmt.Errorf("%w: invalid batch callback queue", ErrSerialization)
	}
	c, err := opts.Concurrency.normalized()
	if err != nil {
		return BatchCallback{}, err
	}
	data, err := jobrun.Encode(args)
	if err != nil {
		return BatchCallback{}, err
	}
	raw := jsontext.Value(data)
	return BatchCallback{Queue: Queue[BatchResult](q), Priority: opts.Priority, At: opts.At, Concurrency: c, arguments: &raw}, nil
}

type callbackSpec struct {
	Environment     Environment `json:",omitzero"`
	RequireProducer bool        `json:",omitzero"`
	Queue           string
	Priority        int32
	At              time.Time      `json:",omitzero"`
	Arguments       jsontext.Value `json:",omitzero"`
	KeyDigest       string         `json:",omitzero"`
	Limit           int32          `json:",omitzero"`
	Micros          int64          `json:",omitzero"`
	Discard         bool           `json:",omitzero"`
}

func (cb BatchCallback) spec() (callbackSpec, error) {
	s := callbackSpec{RequireProducer: cb.RequireProducer, Queue: string(cb.Queue), Priority: cb.Priority, At: scheduledAt(cb.At)}
	if !jobrun.ValidQueue(s.Queue) {
		return s, fmt.Errorf("%w: invalid batch callback queue", ErrSerialization)
	}
	if cb.arguments != nil {
		s.Arguments = *cb.arguments
		if err := checkJSONB(s.Arguments); err != nil {
			return s, err
		}
	}
	if err := cb.Concurrency.checkCallback(); err != nil {
		return s, err
	}
	c, err := cb.Concurrency.normalized()
	if err != nil {
		return s, err
	}
	if c.Key != "" {
		s.KeyDigest = hex.EncodeToString(c.digest(s.Queue))
		s.Limit, s.Micros, s.Discard = c.Limit, waitMicros(c.Duration), c.OnConflict == Discard
	}
	return s, nil
}

type BatchOptions struct {
	Description                    string
	Metadata                       any
	OnSuccess, OnFailure, OnFinish BatchCallback
}

// StartBatch runs add inside a transaction or savepoint. Pass id via Options.Batch
// on each participating enqueue. An empty batch attempts completion immediately.
func StartBatch(ctx context.Context, db record.DB, opts BatchOptions, add func(record.Tx, BatchID) error) (BatchID, error) {
	if isSQLite(db) {
		return sqliteStartBatch(ctx, db, opts, add)
	}
	if !validText(opts.Description) {
		return 0, fmt.Errorf("%w: invalid batch description", ErrSerialization)
	}
	metadata, err := marshalPayload(opts.Metadata)
	if err != nil {
		return 0, err
	}
	args := []any{opts.Description, metadata}
	for _, cb := range []BatchCallback{opts.OnSuccess, opts.OnFailure, opts.OnFinish} {
		if cb.Queue == "" {
			if cb != (BatchCallback{}) {
				return 0, errors.New("job: missing batch callback queue")
			}
			args = append(args, nil)
		} else {
			spec, specErr := cb.spec()
			if specErr != nil {
				return 0, specErr
			}
			spec.Environment = CurrentEnvironment(ctx)
			args = append(args, spec)
		}
	}
	var progress *Event
	if checkErr := checkPostgres(db); checkErr != nil {
		return 0, checkErr
	}
	id, err := promotionTransaction(ctx, db, func(tx record.Tx) (BatchID, error) {
		var id BatchID
		if insertErr := record.ScanRow(ctx, tx, `INSERT INTO grail_jobs.batches(description,metadata,on_success,on_failure,on_finish)
 VALUES($1,$2,$3,$4,$5) RETURNING id`, args, &id); insertErr != nil {
			return 0, insertErr
		}
		if add != nil {
			if addErr := add(tx, id); addErr != nil {
				return 0, addErr
			}
		}
		var empty bool
		if startErr := record.ScanRow(ctx, tx, "UPDATE grail_jobs.batches SET started_at=clock_timestamp() WHERE id=$1 RETURNING pending=0", []any{id}, &empty); startErr != nil {
			return 0, startErr
		}
		if empty {
			if _, finishErr := tx.Exec(ctx, "SELECT grail_jobs.finish_batch($1)", id); finishErr != nil {
				return 0, finishErr
			}
			if observer(ctx) != nil {
				progress = batchProgress(ctx, tx, id)
			}
		}
		return id, nil
	})
	if err == nil && progress != nil {
		_, progress.InTransaction = db.(record.Tx)
		observer(ctx).emit(ctx, *progress)
	}
	return id, err
}

func batchProgress(ctx context.Context, tx record.Tx, id BatchID) *Event {
	events := []Event{{BatchID: id}}
	readBatchProgress(ctx, tx, events)
	return &events[0]
}

// Read all affected batches in one snapshot, in the caller's order. Isolate
// observation failures so a missing status view cannot undo an acknowledgement.
func readBatchProgress(ctx context.Context, tx record.Tx, events []Event) {
	ids := make([]BatchID, len(events))
	for i := range events {
		ids[i] = events[i].BatchID
	}
	err := tx.Transaction(ctx, func(read record.Tx) (failure error) {
		rows, err := read.Query(ctx, `SELECT total,pending,total-pending-failed,failed,
 finished_at IS NOT NULL,CASE WHEN pending=0 THEN coalesce(callback_error,'') ELSE '' END
 FROM unnest($1::bigint[]) WITH ORDINALITY AS input(batch_id,n)
 JOIN grail_jobs.batch_status s ON s.id=input.batch_id ORDER BY input.n`, ids)
		if err != nil {
			return err
		}
		defer func() { failure = errors.Join(failure, rows.Close()) }()
		for i := range events {
			if !rows.Next() {
				if err := rows.Err(); err != nil {
					return err
				}
				return sql.ErrNoRows
			}
			e := &events[i]
			var finished bool
			if err := rows.Scan(&e.TotalJobs, &e.PendingJobs, &e.CompletedJobs, &e.FailedJobs, &finished, &e.CallbackError); err != nil {
				return err
			}
			if countErr := jobrun.CheckCounts(e.TotalJobs, e.PendingJobs, e.CompletedJobs, e.FailedJobs); countErr != nil {
				return countErr
			}
			switch {
			case e.CallbackError != "":
				e.Kind = BatchProgressError
			case finished:
				e.Kind = FinishBatch
			default:
				e.Kind = BatchProgress
			}
		}
		return rows.Err()
	})
	if err == nil {
		return
	}
	for i := range events {
		e := &events[i]
		e.Kind, e.Err = BatchProgressError, err
		e.TotalJobs, e.PendingJobs, e.CompletedJobs, e.FailedJobs, e.CallbackError = 0, 0, 0, 0, ""
	}
}

// First attempts age from batch start. Failed callbacks move to the back
// on every attempt. A fixed preference for either group can starve the other.
const drainedBatches = ` FROM grail_jobs.batches s WHERE pending=0 AND started_at IS NOT NULL AND finished_at IS NULL`
const callbackOrder = ` ORDER BY coalesce(callback_attempt,started_at),id`
const sweepPage = `SELECT id,total,failed` + drainedBatches + ` AND NOT ` + jobrun.AwaitingProducer + `
 AND coalesce(callback_attempt,started_at) < coalesce($2::timestamptz,'infinity')` + callbackOrder + ` LIMIT $1 FOR UPDATE SKIP LOCKED`

// SweepBatches retries stalled completion callbacks without rerunning members.
func (d Dispatcher) SweepBatches(ctx context.Context, db record.DB) (int64, error) {
	if isSQLite(db) {
		return d.sqliteSweepBatches(ctx, db)
	}
	if checkErr := d.validate(); checkErr != nil {
		return 0, checkErr
	}
	size := d.settings().BatchSize
	if db == nil {
		return 0, errors.New("job: missing database")
	}
	if checkErr := checkPostgres(db); checkErr != nil {
		return 0, checkErr
	}
	var sweep batchSweep
	return sweep.page(ctx, db, size)
}

// Keep the first statement's database time across pages. finish_batch
// timestamps failed attempts with clock_timestamp(), moving those rows
// beyond this pass even if every callback on the page failed.
type batchSweep struct {
	before    *time.Time
	attempted int
}

func (s *batchSweep) page(ctx context.Context, db record.DB, size int) (n int64, err error) {
	s.attempted = 0
	if o := observer(ctx); o != nil {
		start := time.Now()
		_, nested := db.(record.Tx)
		defer func() {
			o.emit(ctx, Event{Kind: SweepStalledBatches, Count: s.attempted, Affected: n, Duration: time.Since(start), Err: err, InTransaction: nested})
		}()
	}
	if size <= 0 {
		return 0, errors.New("job: expected a positive batch size")
	}
	const stalled = ` FROM (` + sweepPage + `) s`
	const counts = `SELECT coalesce($2::timestamptz,statement_timestamp()),count(*),`
	o := observer(ctx)
	if o == nil {
		err = record.ScanRow(ctx, db, counts+`count(*) FILTER (WHERE grail_jobs.finish_batch(id))`+stalled, []any{size, s.before}, &s.before, &s.attempted, &n)
		return n, err
	}
	// Capture successful finishes in the same statement as the retry. Only
	// locked, drained batches are eligible, so their counts are already final.
	var finished []struct {
		ID            BatchID
		Total, Failed int64
	}
	err = promotionQuery(ctx, db, func(db record.DB) error {
		return record.ScanRow(ctx, db, counts+`jsonb_agg(jsonb_build_object('ID',id,'Total',total,'Failed',failed))
 FILTER (WHERE grail_jobs.finish_batch(id))`+stalled, []any{size, s.before}, &s.before, &s.attempted, &finished)
	})
	if err != nil {
		return 0, err
	}
	_, nested := db.(record.Tx)
	for _, b := range finished {
		o.emit(ctx, Event{Kind: FinishBatch, BatchID: b.ID, InTransaction: nested,
			TotalJobs: b.Total, CompletedJobs: b.Total - b.Failed, FailedJobs: b.Failed})
	}
	return int64(len(finished)), nil
}

// BatchMaintenance starts a sweep on first use. PostgreSQL then sweeps at most
// once per minute, and SQLite on every poll. Each poll attempts one page, even when workers share it.
func (d Dispatcher) BatchMaintenance(db record.DB) Poll {
	if isSQLite(db) {
		return d.sqliteBatchMaintenance(db)
	}
	if err := d.validate(); err != nil {
		return func(context.Context) (bool, error) { return false, err }
	}
	size := d.settings().BatchSize
	if err := checkPostgres(db); err != nil {
		return func(context.Context) (bool, error) { return false, err }
	}
	var before *time.Time
	return MaintenancePoll(func(ctx context.Context) (int64, bool, error) {
		sweep := batchSweep{before: before}
		before = nil
		n, err := sweep.page(ctx, db, size)
		if err == nil && sweep.attempted == size {
			before = sweep.before
		}
		return n, before != nil, err
	})
}

// CallbackProducer handles a callback explicitly marked RequireProducer.
type CallbackProducer struct {
	run    func(context.Context, record.Tx, callbackSpec, BatchResult) error
	sqlite func(context.Context, *sqlite.Tx, sqliteCallback, BatchResult) error
	queue  string
}

// ForCallbacks registers a producer for plain or argument-bearing batch results.
func ForCallbacks[T CallbackPayload](p Producer[T]) CallbackProducer {
	return CallbackProducer{queue: string(p.Queue), sqlite: sqliteForCallbacks(p), run: func(ctx context.Context, tx record.Tx, spec callbackSpec, result BatchResult) error {
		ctx, err := WithEnvironment(ctx, spec.Environment)
		if err != nil {
			return err
		}
		var value T
		if value.hasArguments() != (spec.Arguments != nil) {
			return errors.New("job: callback arguments do not match producer")
		}
		payload, err := json.Marshal(BatchNotification[jsontext.Value]{BatchResult: result, Arguments: spec.Arguments}, wirejson.Stored())
		if err != nil {
			return err
		}
		return p.runStored(ctx, tx, payload, Options{At: spec.At, Priority: spec.Priority}, func(ctx context.Context, data []byte, opts Options) error {
			if opts.StartWithin != 0 {
				return errCallbackLimit
			}
			spec.At, spec.Priority = scheduledAt(opts.At), opts.Priority
			if opts.Concurrency != (Concurrency{}) {
				override, err := (BatchCallback{Queue: Queue[BatchResult](spec.Queue), Concurrency: opts.Concurrency}).spec()
				if err != nil {
					return err
				}
				spec.KeyDigest, spec.Limit, spec.Micros, spec.Discard = override.KeyDigest, override.Limit, override.Micros, override.Discard
			}
			// The completion snapshot belongs to the batch. Only custom
			// arguments and scheduling options can change in the hook.
			if spec.Arguments != nil {
				var changed struct{ Arguments jsontext.Value }
				if err := json.Unmarshal(data, &changed, wirejson.Stored()); err != nil {
					return err
				}
				spec.Arguments = changed.Arguments
			}
			spec.Environment = CurrentEnvironment(ctx)
			return insertCallback(ctx, tx, spec, result)
		})
	}}
}

// A callback that is dropped would leave its batch without the work that follows it.
var errCallbackLimit = errors.New("job: batch callbacks can't use StartWithin")

func insertCallback(ctx context.Context, tx record.Tx, spec callbackSpec, result BatchResult) error {
	_, err := tx.Exec(ctx, "SELECT grail_jobs.enqueue_batch_callback($1,$2)", spec, result)
	return err
}

const producerPage = `SELECT id,callback_attempt` + drainedBatches + ` AND ` + jobrun.AwaitingProducer + `
 AND (callback_attempt IS NULL OR callback_attempt<=now()-interval '1 minute')` + callbackOrder + ` LIMIT 1 FOR UPDATE SKIP LOCKED`

// A hook that never answers takes its transaction with it, and with that the record of the
// attempt. The batch would stay the oldest one and keep every other waiting. Another worker
// may have finished it or tried again since, so change nothing then.
func postponeCallback(ctx context.Context, db record.DB, id BatchID, last *time.Time) error {
	const canceled = "57014" // As PostgreSQL calls it.
	return limitCall(ctx, limitsFor(ctx).call, func(ctx context.Context) error {
		_, err := db.Exec(ctx, `UPDATE grail_jobs.batches SET callback_error=$2,callback_attempt=clock_timestamp()
 WHERE id=$1 AND finished_at IS NULL AND callback_attempt IS NOT DISTINCT FROM $3`, id, canceled, last)
		return err
	})
}

// BatchCallbacks polls one drained batch requiring application producers.
// Register every required queue on each worker running this poller.
// Check registration before starting the worker. A missing database or
// an invalid or duplicate producer returns an error and no poller.
func BatchCallbacks(db record.DB, producers ...CallbackProducer) (Poll, error) {
	if isSQLite(db) {
		return sqliteBatchCallbacks(db, producers...)
	}
	registered := make(map[string]CallbackProducer, len(producers))
	for _, p := range producers {
		if !jobrun.ValidQueue(p.queue) || p.run == nil || registered[p.queue].run != nil {
			return nil, errors.New("job: invalid or duplicate callback producer")
		}
		registered[p.queue] = p
	}
	if checkErr := checkPostgres(db); checkErr != nil {
		return nil, checkErr
	}
	return func(ctx context.Context) (bool, error) {
		var id BatchID
		var event *Event
		var last *time.Time // The attempt before this one.
		hooked := false     // A producer was still running when its time ran out.
		o := observer(ctx)
		var failure error
		_, nested := db.(record.Tx)
		_, err := limitClaim(ctx, db, func(claiming context.Context, limit *claimLimit) (struct{}, error) {
			return struct{}{}, observePromotions(claiming, db, func(tx record.Tx) error {
				limit.begun = true
				err := record.ScanRow(claiming, tx, producerPage, nil, &id, &last)
				if errors.Is(err, sql.ErrNoRows) {
					return nil
				}
				if err != nil {
					return err
				}
				if o != nil && !nested {
					hookErr := tx.AfterCommit(func() { o.emit(ctx, *event); event = nil })
					if hookErr != nil && !errors.Is(hookErr, record.ErrUnmanagedTransaction) {
						return hookErr
					}
				}
				// Its producers can run application hooks, which get longer than a claim.
				if err = limit.stop(); err != nil {
					return err
				}
				finishing := limit.within(claimed(ctx))
				limit.start(limitsFor(ctx).app)
				failure, err = workSavepoint(finishing, tx, false, func(work record.Tx) error {
					return finishWithProducers(finishing, work, id, registered, &hooked)
				})
				if err != nil {
					return err
				}
				if failure != nil {
					code := "GB002"
					// Retry contention with a fresh transaction. A conflict did
					// not consume the application's callback attempt.
					if record.IsRetryable(failure) {
						return failure
					}
					var pg interface{ SQLState() string }
					if errors.As(failure, &pg) {
						code = pg.SQLState()
					}
					if _, err := tx.Exec(claiming, `UPDATE grail_jobs.batches SET callback_error=$2,callback_attempt=clock_timestamp() WHERE id=$1`, id, code); err != nil {
						return errors.Join(failure, err)
					}
				}
				if o != nil {
					event = batchProgress(claiming, tx, id)
					event.InTransaction = nested
				}
				return nil
			})
		})
		if err != nil {
			//nolint:errorlint // Only the limit itself. A stopping worker or a conflict says nothing about the hooks.
			if _, silent := err.(*timeoutError); silent && hooked && !nested && ctx.Err() == nil {
				err = errors.Join(err, postponeCallback(ctx, db, id, last))
			}
			return false, err
		}
		if event != nil {
			o.emit(ctx, *event)
		}
		return id != 0, failure
	}, nil
}

func finishWithProducers(ctx context.Context, tx record.Tx, id BatchID, registered map[string]CallbackProducer, hooked *bool) (err error) {
	defer func() {
		if v := recover(); v != nil {
			assert.Rethrow(v)
			err = errors.New("job: panic during batch callback enqueue")
		}
	}()
	var result BatchResult
	var outcome, finish *callbackSpec
	err = record.ScanRow(ctx, tx, `UPDATE grail_jobs.batches SET finished_at=clock_timestamp(),callback_error=NULL
 WHERE id=$1 AND pending=0 AND started_at IS NOT NULL AND finished_at IS NULL
 RETURNING id,description,metadata,total,total-failed,failed,finished_at,
 CASE WHEN failed>0 THEN on_failure ELSE on_success END,on_finish`, []any{id},
		&result.ID, &result.Description, &result.Metadata, &result.Total, &result.Completed, &result.Failed, &result.FinishedAt, &outcome, &finish)
	if err != nil {
		return err
	}
	for _, spec := range []*callbackSpec{outcome, finish} {
		if spec == nil {
			continue
		}
		if !spec.RequireProducer {
			err = insertCallback(ctx, tx, *spec, result)
		} else {
			p, ok := registered[spec.Queue]
			if !ok {
				return fmt.Errorf("job: missing batch callback producer for %q", spec.Queue)
			}
			err = tx.Transaction(ctx, func(work record.Tx) error {
				defer func() { *hooked = ctx.Err() != nil }() // A hook can also panic by then.
				return p.run(ctx, work, *spec, result)
			})
			if hookSkipped(err) {
				continue
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}
