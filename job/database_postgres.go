package job

import (
	"context"
	"errors"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

func checkPostgres(db record.DB) error {
	if nilHandle(db) || db.Dialect() != arel.PostgreSQL {
		return record.ErrDialectMismatch
	}
	return nil
}

func checkPool(db record.DB) error {
	if checkErr := checkPostgres(db); checkErr != nil {
		return checkErr
	}
	pool, ok := db.(interface{ IsPool() bool })
	if !ok || !pool.IsPool() {
		return errors.New("job: expected a PostgreSQL pool")
	}
	return nil
}

func aborted(tx record.Tx) bool {
	state, ok := tx.(interface{ Aborted() bool })
	return ok && state.Aborted()
}

type copier interface {
	CopyFrom(context.Context, []string, []string, int, func(int) ([]any, error)) error
}
