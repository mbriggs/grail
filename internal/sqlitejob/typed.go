package sqlitejob

import (
	"context"
	"database/sql"
	"encoding/json"

	"grail/internal/jobrun"
)

// Queue is the typed inventory trial. Encoding happens before insertion.
// A decoding error parks the claim before the handler runs.
type Queue[T any] string

func (q Queue[T]) Enqueue(ctx context.Context, tx writer, value T) error {
	if q == "" {
		return errSchedule
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return Enqueue(ctx, tx, string(q), payload)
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
