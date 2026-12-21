package sqlitejob

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/wirejson"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

// CallbackProducer handles deliveries marked RequireProducer.
type CallbackProducer struct {
	run   func(context.Context, *sqlite.Tx, callback, job.BatchResult) error
	queue string
}

// ForCallbacks registers a typed hook for one callback queue. Only the
// custom arguments and scheduling options can change the delivered job.
func ForCallbacks[T job.CallbackPayload](p Producer[T]) CallbackProducer {
	return CallbackProducer{queue: string(p.Queue), run: func(ctx context.Context, tx *sqlite.Tx, c callback, b job.BatchResult) error {
		var e job.Entry[T]
		_, plain := any(e.Value).(job.BatchResult)
		if plain != (c.Arguments == nil) {
			return errors.New("sqlitejob: callback arguments do not match producer")
		}
		e.Options.Priority = c.Priority
		if c.Due != nil {
			e.Options.At = time.UnixMilli(*c.Due).UTC()
		}
		payload, err := c.payload(b)
		if err != nil {
			return err
		}
		encode, err := jobrun.Stored(payload, &e.Value, jobrun.Encode)
		if err != nil {
			return err
		}
		return p.AroundEnqueue.run(ctx, tx, &e, func(inner context.Context) error {
			if e.Options.Batch != 0 {
				return errors.New("sqlitejob: batch callbacks cannot join a batch")
			}
			updated, err := c.override(e.Options)
			if err != nil {
				return err
			}
			if !plain {
				data, encodeErr := encode()
				if encodeErr != nil {
					return encodeErr
				}
				var changed struct{ Arguments jsontext.Value }
				if decodeErr := json.Unmarshal(data, &changed, wirejson.Stored()); decodeErr != nil {
					return decodeErr
				}
				updated.Arguments = changed.Arguments
			}
			env, err := environment(inner)
			if err != nil {
				return err
			}
			return updated.enqueue(inner, tx, b, env)
		})
	}}
}

func (c callback) override(opts job.Options) (callback, error) {
	updated, err := (BatchCallback{Queue: Queue[job.BatchResult](c.Queue), At: opts.At, Priority: opts.Priority, Concurrency: opts.Concurrency}).spec()
	if opts.Concurrency == (job.Concurrency{}) {
		updated.Digest, updated.Capacity, updated.Duration, updated.Discard = c.Digest, c.Capacity, c.Duration, c.Discard
	}
	return updated, err
}

// BatchCallbacks polls one drained batch needing application hooks. Register
// every required producer on each replica. An enqueue error rolls back both
// deliveries and is returned after recording the retry.
// Check registration before starting the worker. A missing database or
// an invalid or duplicate producer returns an error and no poller.
func BatchCallbacks(handle record.DB, producers ...CallbackProducer) (job.Poll, error) {
	db, poolErr := sqlite.UnwrapPool(handle)
	if poolErr != nil {
		return nil, poolErr
	}
	registered := make(map[string]CallbackProducer, len(producers))
	for _, p := range producers {
		if !jobrun.ValidQueue(p.queue) || p.run == nil || registered[p.queue].run != nil {
			return nil, errors.New("sqlitejob: invalid or duplicate callback producer")
		}
		registered[p.queue] = p
	}
	return func(ctx context.Context) (bool, error) {
		var id job.BatchID
		err := db.QueryRowContext(ctx, "SELECT id FROM grail_jobs_batches WHERE "+dueBatch+" AND "+jobrun.SQLiteNeedsProducer+" ORDER BY retry_at,id LIMIT 1").Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		result, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (completion, error) {
			return finishBatch(ctx, tx, id, registered)
		})
		if err != nil {
			return false, err
		}
		return result.finished || result.failure != nil, result.failure
	}, nil
}

func enqueuePair(ctx context.Context, tx *sqlite.Tx, b job.BatchResult, env []byte, producers map[string]CallbackProducer, pair ...callback) (err error) {
	defer func() {
		if v := recover(); v != nil {
			assert.Rethrow(v)
			err = errors.New("sqlitejob: panic during batch callback enqueue")
		}
	}()
	for _, c := range pair {
		if !c.RequireProducer {
			if err := c.enqueue(ctx, tx, b, env); err != nil {
				return err
			}
			continue
		}
		p, ok := producers[c.Queue]
		if !ok {
			return fmt.Errorf("sqlitejob: missing batch callback producer for %q", c.Queue)
		}
		inner, err := restoreEnvironment(ctx, env)
		if err != nil {
			return err
		}
		err = sqlite.TransactionFunc(inner, tx, func(work *sqlite.Tx) error { return p.run(inner, work, c, b) })
		if err != nil && !errtree.Exact(err, jobrun.ErrHookSkipped) {
			return err
		}
	}
	return nil
}
