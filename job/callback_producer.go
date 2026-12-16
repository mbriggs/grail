package job

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/record"
)

// CallbackProducer handles a callback explicitly marked RequireProducer.
type CallbackProducer struct {
	queue string
	run   func(context.Context, pgx.Tx, callbackSpec, BatchResult) error
}

func (BatchResult) hasArguments() bool          { return false }
func (BatchNotification[T]) hasArguments() bool { return true }

// CallbackPayload restricts producer registration to BatchResult and BatchNotification[T].
type CallbackPayload interface{ hasArguments() bool }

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
		payload, err := json.Marshal(BatchNotification[json.RawMessage]{BatchResult: result, Arguments: spec.Arguments})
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
				var changed struct{ Arguments json.RawMessage }
				if err := json.Unmarshal(data, &changed); err != nil {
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
func BatchCallbacks(db record.DB, producers ...CallbackProducer) Poll {
	registered := make(map[string]CallbackProducer, len(producers))
	for _, p := range producers {
		if p.queue == "" || p.run == nil || registered[p.queue].run != nil {
			return func(context.Context) (bool, error) {
				return false, errors.New("job: invalid or duplicate callback producer")
			}
		}
		registered[p.queue] = p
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
				err := record.AfterCommit(tx, func() { o.emit(ctx, *event); event = nil })
				if err != nil && !errors.Is(err, record.ErrUnmanagedTransaction) {
					return err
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
	}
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
			if err == errHookSkipped {
				continue
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}
