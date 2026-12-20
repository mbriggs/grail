//go:build !grail_sqlite

package job

import (
	"context"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/wirejson"
	"github.com/mbriggs/grail/record"
)

func batchError(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "GB001" {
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
	RequireProducer bool        `json:",omitempty"`
	arguments       *jsontext.Value
}

// Callback snapshots arguments when the callback is configured. The callback
// is independent of the batch it reports on and cannot join another batch.
func Callback[T any](q Queue[BatchNotification[T]], args T, opts Options) (BatchCallback, error) {
	if q == "" || opts.Batch != 0 {
		return BatchCallback{}, errors.New("job: callback requires a queue and no batch membership")
	}
	if !jobrun.ValidQueue(string(q)) {
		return BatchCallback{}, fmt.Errorf("%w: invalid batch callback queue", ErrSerialization)
	}
	c, err := opts.Concurrency.normalized()
	if err != nil {
		return BatchCallback{}, err
	}
	data, err := marshalPayload(args)
	if err != nil {
		return BatchCallback{}, err
	}
	raw := jsontext.Value(data)
	return BatchCallback{Queue: Queue[BatchResult](q), Priority: opts.Priority, At: opts.At, Concurrency: c, arguments: &raw}, nil
}

type callbackSpec struct {
	Environment     Environment `json:",omitzero"`
	RequireProducer bool        `json:",omitempty"`
	Queue           string
	Priority        int32
	At              time.Time      `json:",omitzero"`
	Arguments       jsontext.Value `json:",omitempty"`
	KeyDigest       string         `json:",omitempty"`
	Limit           int32          `json:",omitempty"`
	Micros          int64          `json:",omitempty"`
	Discard         bool           `json:",omitempty"`
}

func (cb BatchCallback) spec() (callbackSpec, error) {
	s := callbackSpec{RequireProducer: cb.RequireProducer, Queue: string(cb.Queue), Priority: cb.Priority, At: scheduledAt(cb.At)}
	if !jobrun.ValidQueue(s.Queue) {
		return s, fmt.Errorf("%w: invalid batch callback queue", ErrSerialization)
	}
	if cb.arguments != nil {
		s.Arguments = *cb.arguments
	}
	c, err := cb.Concurrency.normalized()
	if err != nil {
		return s, err
	}
	if c.Key != "" {
		s.KeyDigest = hex.EncodeToString(c.digest(s.Queue))
		s.Limit, s.Micros, s.Discard = c.Limit, waitInterval(c.Duration).Microseconds, c.DiscardOnConflict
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
func StartBatch(ctx context.Context, db record.DB, opts BatchOptions, add func(pgx.Tx, BatchID) error) (BatchID, error) {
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
	id, err := promotionTransaction(ctx, db, func(tx pgx.Tx) (BatchID, error) {
		var id BatchID
		if insertErr := tx.QueryRow(ctx, `INSERT INTO grail_jobs.batches(description,metadata,on_success,on_failure,on_finish)
 VALUES($1,$2,$3,$4,$5) RETURNING id`, args...).Scan(&id); insertErr != nil {
			return 0, insertErr
		}
		if add != nil {
			if addErr := add(tx, id); addErr != nil {
				return 0, addErr
			}
		}
		var empty bool
		if startErr := tx.QueryRow(ctx, "UPDATE grail_jobs.batches SET started_at=clock_timestamp() WHERE id=$1 RETURNING pending=0", id).Scan(&empty); startErr != nil {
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
		_, progress.InTransaction = db.(pgx.Tx)
		observer(ctx).emit(ctx, *progress)
	}
	return id, err
}

func batchProgress(ctx context.Context, tx pgx.Tx, id BatchID) *Event {
	events := []Event{{BatchID: id}}
	readBatchProgress(ctx, tx, events)
	return &events[0]
}

// Read all affected batches in one snapshot, in the caller's order. Isolate
// observation failures so a missing status view cannot undo an acknowledgement.
func readBatchProgress(ctx context.Context, tx pgx.Tx, events []Event) {
	ids := make([]BatchID, len(events))
	for i := range events {
		ids[i] = events[i].BatchID
	}
	err := pgx.BeginFunc(ctx, tx, func(read pgx.Tx) error {
		rows, err := read.Query(ctx, `SELECT total,pending,total-pending-failed,failed,
 finished_at IS NOT NULL,CASE WHEN pending=0 THEN coalesce(callback_error,'') ELSE '' END
 FROM unnest($1::bigint[]) WITH ORDINALITY AS input(batch_id,n)
 JOIN grail_jobs.batch_status s ON s.id=input.batch_id ORDER BY input.n`, ids)
		if err != nil {
			return err
		}
		defer rows.Close()
		for i := range events {
			if !rows.Next() {
				if err := rows.Err(); err != nil {
					return err
				}
				return pgx.ErrNoRows
			}
			e := &events[i]
			var finished bool
			if err := rows.Scan(&e.TotalJobs, &e.PendingJobs, &e.CompletedJobs, &e.FailedJobs, &finished, &e.CallbackError); err != nil {
				return err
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
		rows.Close()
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

// Keep status readers and ordinary sweeps compatible with pre-15 databases.
// This mirrors the selection in grail_jobs.producer_batches.
const needsProducer = `(coalesce(on_finish ? 'RequireProducer',false)
 OR coalesce((CASE WHEN failed>0 THEN on_failure ELSE on_success END) ? 'RequireProducer',false))`

// First attempts age from batch start. Failed callbacks move to the back
// on every attempt. A fixed preference for either group can starve the other.
// Migration 25 indexes this order for both locking queries.
const drainedBatches = ` FROM grail_jobs.batches WHERE pending=0 AND started_at IS NOT NULL AND finished_at IS NULL`
const callbackOrder = ` ORDER BY coalesce(callback_attempt,started_at),id`
const sweepPage = `SELECT id,total,failed` + drainedBatches + ` AND NOT ` + needsProducer + `
 AND coalesce(callback_attempt,started_at) < coalesce($2::timestamptz,'infinity')` + callbackOrder + ` LIMIT $1 FOR UPDATE SKIP LOCKED`

const awaitingProducer = `EXISTS(SELECT FROM grail_jobs.batches b WHERE b.id=s.id
 AND b.pending=0 AND b.started_at IS NOT NULL AND b.finished_at IS NULL AND ` + needsProducer + `)`

func (id BatchID) Status(ctx context.Context, db queryRow) (BatchStatus, error) {
	var b BatchStatus
	err := db.QueryRow(ctx, `SELECT id,description,metadata,total,pending,total-pending-failed,failed,
 started_at,finished_at,coalesce(callback_error,''),`+awaitingProducer+` FROM grail_jobs.batch_status s WHERE id=$1`, id).
		Scan(&b.ID, &b.Description, &b.Metadata, &b.Total, &b.Pending, &b.Completed, &b.Failed, &b.StartedAt, &b.FinishedAt, &b.CallbackError, &b.AwaitingProducer)
	return b, err
}

// SweepBatches retries stalled completion callbacks without rerunning members.
func SweepBatches(ctx context.Context, db queryRow, size int) (int64, error) {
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

func (s *batchSweep) page(ctx context.Context, db queryRow, size int) (n int64, err error) {
	s.attempted = 0
	if o := observer(ctx); o != nil {
		start := time.Now()
		_, nested := db.(pgx.Tx)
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
		err = db.QueryRow(ctx, counts+`count(*) FILTER (WHERE grail_jobs.finish_batch(id))`+stalled, size, s.before).Scan(&s.before, &s.attempted, &n)
		return n, err
	}
	// Capture successful finishes in the same statement as the retry. Only
	// locked, drained batches are eligible, so their counts are already final.
	var finished []struct {
		ID            BatchID
		Total, Failed int64
	}
	err = promotionQuery(ctx, db, func(db queryRow) error {
		return db.QueryRow(ctx, counts+`jsonb_agg(jsonb_build_object('ID',id,'Total',total,'Failed',failed))
 FILTER (WHERE grail_jobs.finish_batch(id))`+stalled, size, s.before).Scan(&s.before, &s.attempted, &finished)
	})
	if err != nil {
		return 0, err
	}
	_, nested := db.(pgx.Tx)
	for _, b := range finished {
		o.emit(ctx, Event{Kind: FinishBatch, BatchID: b.ID, InTransaction: nested,
			TotalJobs: b.Total, CompletedJobs: b.Total - b.Failed, FailedJobs: b.Failed})
	}
	return int64(len(finished)), nil
}

// ClearBatches deletes at most size successful batches older than before.
func ClearBatches(ctx context.Context, db record.Execer, before time.Time, size int) (n int64, err error) {
	defer observeChange(ctx, db, "", ClearFinishedBatches, size)(&n, &err)
	if before.IsZero() || size <= 0 {
		return 0, errors.New("job: expected a cutoff and positive batch size")
	}
	tag, err := db.Exec(ctx, `DELETE FROM grail_jobs.batches WHERE id IN (
 SELECT id FROM grail_jobs.batches WHERE failed=0 AND finished_at<$1
 ORDER BY finished_at,id LIMIT $2 FOR UPDATE SKIP LOCKED)`, before, size)
	return tag.RowsAffected(), err
}

// Batches returns the newest batches first. Pass zero for the first page and
// the last ID on a page to continue.
func Batches(ctx context.Context, db record.DB, before BatchID, size int) ([]BatchSummary, error) {
	if before < 0 || size <= 0 {
		return nil, errors.New("job: invalid batch cursor or size")
	}
	rows, err := db.Query(ctx, `SELECT id,total,pending,total-pending-failed,failed,finished_at,coalesce(callback_error,''),`+awaitingProducer+`
 FROM grail_jobs.batch_status s WHERE $1::bigint=0 OR id<$1 ORDER BY id DESC LIMIT $2`, before, size)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (BatchSummary, error) {
		var b BatchSummary
		scanErr := row.Scan(&b.ID, &b.Total, &b.Pending, &b.Completed, &b.Failed, &b.FinishedAt, &b.CallbackError, &b.AwaitingProducer)
		return b, scanErr
	})
}

// BatchMaintenance starts a sweep on first use and at most once per minute
// thereafter. Each poll attempts one page, even when workers share it.
func BatchMaintenance(db queryRow) Poll {
	var before *time.Time
	return MaintenancePoll(func(ctx context.Context) (int64, bool, error) {
		sweep := batchSweep{before: before}
		before = nil
		n, err := sweep.page(ctx, db, DefaultBatchSize)
		if err == nil && sweep.attempted == DefaultBatchSize {
			before = sweep.before
		}
		return n, before != nil, err
	})
}

// CallbackProducer handles a callback explicitly marked RequireProducer.
type CallbackProducer struct {
	run   func(context.Context, pgx.Tx, callbackSpec, BatchResult) error
	queue string
}

// ForCallbacks registers a producer for plain or argument-bearing batch results.
func ForCallbacks[T CallbackPayload](p Producer[T]) CallbackProducer {
	return CallbackProducer{queue: string(p.Queue), run: func(ctx context.Context, tx pgx.Tx, spec callbackSpec, result BatchResult) error {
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

func insertCallback(ctx context.Context, tx pgx.Tx, spec callbackSpec, result BatchResult) error {
	_, err := tx.Exec(ctx, "SELECT grail_jobs.enqueue_batch_callback($1,$2)", spec, result)
	return err
}

const producerPage = `SELECT id` + drainedBatches + ` AND ` + needsProducer + `
 AND (callback_attempt IS NULL OR callback_attempt<=now()-interval '1 minute')` + callbackOrder + ` LIMIT 1 FOR UPDATE SKIP LOCKED`

// BatchCallbacks polls one drained batch requiring application producers.
// Register every required queue on each worker running this poller.
// Check registration before starting the worker. A missing database or
// an invalid or duplicate producer returns an error and no poller.
func BatchCallbacks(db record.DB, producers ...CallbackProducer) (Poll, error) {
	registered := make(map[string]CallbackProducer, len(producers))
	for _, p := range producers {
		if !jobrun.ValidQueue(p.queue) || p.run == nil || registered[p.queue].run != nil {
			return nil, errors.New("job: invalid or duplicate callback producer")
		}
		registered[p.queue] = p
	}
	if v := reflect.ValueOf(db); !v.IsValid() || (v.Kind() == reflect.Pointer && v.IsNil()) {
		return nil, errors.New("job: missing batch callback database")
	}
	return func(ctx context.Context) (bool, error) {
		var id BatchID
		var event *Event
		o := observer(ctx)
		var failure error
		_, nested := db.(pgx.Tx)
		err := ObservePromotions(ctx, db, func(tx pgx.Tx) error {
			err := tx.QueryRow(ctx, producerPage).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			if o != nil && !nested {
				hookErr := record.AfterCommit(tx, func() { o.emit(ctx, *event); event = nil })
				if hookErr != nil && !errors.Is(hookErr, record.ErrUnmanagedTransaction) {
					return hookErr
				}
			}
			failure, err = workSavepoint(ctx, tx, func(work pgx.Tx) error {
				return finishWithProducers(ctx, work, id, registered)
			})
			if err != nil {
				return err
			}
			if failure != nil {
				code := "GB002"
				var pg *pgconn.PgError
				if errors.As(failure, &pg) {
					// Retry with a new snapshot, without recording a callback
					// failure or imposing the application error cooldown.
					if pg.Code == "40001" {
						return failure
					}
					code = pg.Code
				}
				if _, err := tx.Exec(ctx, `UPDATE grail_jobs.batches SET callback_error=$2,callback_attempt=clock_timestamp() WHERE id=$1`, id, code); err != nil {
					return errors.Join(failure, err)
				}
			}
			if o != nil {
				event = batchProgress(ctx, tx, id)
				event.InTransaction = nested
			}
			return nil
		})
		if err != nil {
			return false, err
		}
		if event != nil {
			o.emit(ctx, *event)
		}
		return id != 0, failure
	}, nil
}

func finishWithProducers(ctx context.Context, tx pgx.Tx, id BatchID, registered map[string]CallbackProducer) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("job: panic during batch callback enqueue")
		}
	}()
	var result BatchResult
	var outcome, finish *callbackSpec
	err = tx.QueryRow(ctx, `UPDATE grail_jobs.batches SET finished_at=clock_timestamp(),callback_error=NULL
 WHERE id=$1 AND pending=0 AND started_at IS NOT NULL AND finished_at IS NULL
 RETURNING id,description,metadata,total,total-failed,failed,finished_at,
 CASE WHEN failed>0 THEN on_failure ELSE on_success END,on_finish`, id).
		Scan(&result.ID, &result.Description, &result.Metadata, &result.Total, &result.Completed, &result.Failed, &result.FinishedAt, &outcome, &finish)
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
			err = record.TransactionFunc(ctx, tx, func(work pgx.Tx) error { return p.run(ctx, work, *spec, result) })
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
