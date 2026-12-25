package pg

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// CopyFrom streams rows inside the current transaction. Keep a producer
// error alongside any server error, since COPY runs the source asynchronously.
func (h managed) CopyFrom(ctx context.Context, table, columns []string, count int, row func(int) ([]any, error)) error {
	tx, err := Unwrap(h)
	if err != nil {
		return err
	}
	source := pgx.CopyFromSlice(count, func(i int) ([]any, error) {
		values, failed := row(i)
		return instants(values), failed
	})
	_, err = tx.CopyFrom(ctx, pgx.Identifier(table), columns, source)
	if cause := source.Err(); cause != nil {
		return errors.Join(cause, err)
	}
	return err
}

// Aborted reports whether a failed statement has left the transaction
// unable to execute further statements until rollback.
func (h managed) Aborted() bool {
	tx, err := Unwrap(h)
	return err != nil || tx.Conn().PgConn().TxStatus() != 'T'
}

// ExecBatch pipelines repeated statements and returns one count per command.
func (h managed) ExecBatch(ctx context.Context, query string, args [][]any) ([]int64, error) {
	tx, err := Unwrap(h)
	if err != nil {
		return nil, err
	}
	var batch pgx.Batch
	counts := make([]int64, len(args))
	for i, row := range args {
		batch.Queue(query, instants(row)...).Exec(func(tag pgconn.CommandTag) error {
			counts[i] = tag.RowsAffected()
			return nil
		})
	}
	if err := tx.SendBatch(ctx, &batch).Close(); err != nil {
		return nil, err
	}
	return counts, nil
}
