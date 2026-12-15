package sqlitejob

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"grail/internal/jobrun"
)

// Queue is the typed inventory trial. Encoding happens before insertion.
// A decoding error parks the claim before the handler runs.
type Queue[T any] string

func (q Queue[T]) Enqueue(ctx context.Context, tx writer, value T) error {
	return q.EnqueueAt(ctx, tx, value, time.Time{})
}

// EnqueueAt uses the caller's transaction. Zero means immediate.
func (q Queue[T]) EnqueueAt(ctx context.Context, tx writer, value T, at time.Time) error {
	if q == "" {
		return errSchedule
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return enqueueAt(ctx, tx, string(q), payload, at)
}

func (q Queue[T]) Poll(db *sql.DB, handle func(context.Context, int64, T) error) func(context.Context) (bool, error) {
	if handle == nil || q == "" || db == nil {
		return nil
	}
	r := Runner{Queue: string(q)}
	return func(ctx context.Context) (bool, error) {
		return r.PerformOne(ctx, db, func(work context.Context, id int64, payload []byte) error {
			var value T
			if err := jobrun.Decode(payload, &value); err != nil {
				return err
			}
			return handle(work, id, value)
		})
	}
}
