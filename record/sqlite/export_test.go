package sqlite

import "context"

func Transaction[T any](ctx context.Context, db DB, run func(*Tx) (T, error)) (T, error) {
	return transaction(ctx, db, run)
}

func TransactionFunc(ctx context.Context, db DB, run func(*Tx) error) error {
	return transactionFunc(ctx, db, run)
}
