package job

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
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

// ForCallbacks registers a typed hook for one callback queue. Only the
// custom arguments and scheduling options can change the delivered job.
func sqliteForCallbacks[T CallbackPayload](p Producer[T]) func(context.Context, *sqlite.Tx, sqliteCallback, BatchResult) error {
	return func(ctx context.Context, tx *sqlite.Tx, c sqliteCallback, b BatchResult) error {
		var e Entry[T]
		_, plain := any(e.Value).(BatchResult)
		if plain != (c.Arguments == nil) {
			return errors.New("job: callback arguments do not match producer")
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
				return errors.New("job: batch callbacks cannot join a batch")
			}
			if e.Options.StartWithin != 0 {
				return errCallbackLimit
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
			env, err := sqliteEnvironment(inner)
			if err != nil {
				return err
			}
			return updated.enqueue(inner, tx, b, env)
		})
	}
}

func (c sqliteCallback) override(opts Options) (sqliteCallback, error) {
	updated, err := (BatchCallback{Queue: Queue[BatchResult](c.Queue), At: opts.At, Priority: opts.Priority, Concurrency: opts.Concurrency}).sqliteSpec()
	if opts.Concurrency == (Concurrency{}) {
		updated.Digest, updated.Capacity, updated.Duration, updated.Discard = c.Digest, c.Capacity, c.Duration, c.Discard
	}
	return updated, err
}

// BatchCallbacks polls one drained batch needing application hooks. Register
// every required producer on each replica. An enqueue error rolls back both
// deliveries and is returned after recording the retry.
// Check registration before starting the worker. A missing database or
// an invalid or duplicate producer returns an error and no poller.
func sqliteBatchCallbacks(handle record.DB, producers ...CallbackProducer) (Poll, error) {
	db, poolErr := sqlite.UnwrapPool(handle)
	if poolErr != nil {
		return nil, poolErr
	}
	registered := make(map[string]CallbackProducer, len(producers))
	for _, p := range producers {
		if !jobrun.ValidQueue(p.queue) || p.sqlite == nil || registered[p.queue].sqlite != nil {
			return nil, errors.New("job: invalid or duplicate callback producer")
		}
		registered[p.queue] = p
	}
	return func(ctx context.Context) (bool, error) {
		var id BatchID
		err := db.QueryRowContext(ctx, "SELECT id FROM grail_jobs_batches WHERE "+sqliteDueBatch+" AND "+jobrun.SQLiteNeedsProducer+" ORDER BY retry_at,id LIMIT 1").Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		result, err := sqliteTransaction(ctx, db, func(tx *sqlite.Tx) (sqliteCompletion, error) {
			return sqliteFinishBatch(ctx, tx, id, registered)
		})
		if err != nil {
			return false, err
		}
		return result.finished || result.failure != nil, result.failure
	}, nil
}

func sqliteEnqueuePair(ctx context.Context, tx *sqlite.Tx, b BatchResult, env []byte, producers map[string]CallbackProducer, pair ...sqliteCallback) (err error) {
	defer func() {
		if v := recover(); v != nil {
			assert.Rethrow(v)
			err = errors.New("job: panic during batch callback enqueue")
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
			return fmt.Errorf("job: missing batch callback producer for %q", c.Queue)
		}
		inner, err := restoreSQLiteEnvironment(ctx, env)
		if err != nil {
			return err
		}
		err = sqliteTransactionFunc(inner, tx, func(work *sqlite.Tx) error { return p.sqlite(inner, work, c, b) })
		if err != nil && !errtree.Exact(err, jobrun.ErrHookSkipped) {
			return err
		}
	}
	return nil
}
