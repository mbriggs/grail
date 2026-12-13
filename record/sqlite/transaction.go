package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"grail/record"
	"grail/record/internal/txhooks"
)

// Tx is a SQLite transaction or savepoint. Use it synchronously inside
// Transaction or Savepoint. Grail owns the commit and rollback boundaries.
type Tx struct {
	native       *sql.Tx
	sequence     *uint64
	hooks        txhooks.Hooks
	rollbackOnly error
	closed       bool
}

func (tx *Tx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if tx.closed {
		return nil, sql.ErrTxDone
	}
	return tx.native.ExecContext(ctx, query, args...)
}

func (tx *Tx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if tx.closed {
		return nil, sql.ErrTxDone
	}
	return tx.native.QueryContext(ctx, query, args...)
}

// Row exposes the deferred errors and scan semantics of database/sql.Row.
type Row interface {
	Err() error
	Scan(...any) error
}

type closedRow struct{}

func (closedRow) Err() error        { return sql.ErrTxDone }
func (closedRow) Scan(...any) error { return sql.ErrTxDone }

// QueryRowContext never submits SQL from a completed scope to its parent.
func (tx *Tx) QueryRowContext(ctx context.Context, query string, args ...any) Row {
	if tx.closed {
		return closedRow{}
	}
	return tx.native.QueryRowContext(ctx, query, args...)
}

// TransactionCallbacks exposes this managed scope to shared record writes.
func (tx *Tx) TransactionCallbacks() record.TransactionCallbacks { return Callbacks(tx) }

// AfterCommit runs f after outer commit, or immediately for a pool.
func AfterCommit(db DB, f func()) error { return Callbacks(db).AfterCommit(f) }

// AfterRollback runs f if this savepoint or an enclosing transaction rolls back.
func AfterRollback(db DB, f func()) error { return Callbacks(db).AfterRollback(f) }

// Callbacks selects a SQLite handle for record.AfterAllTransactionsCommit.
func Callbacks(db DB) record.TransactionCallbacks {
	var hooks *txhooks.Hooks
	switch db := db.(type) {
	case *Tx:
		if db == nil || db.native == nil {
			return record.TransactionCallbacks{}
		}
		hooks = &db.hooks
	case *sql.DB:
		if db == nil {
			return record.TransactionCallbacks{}
		}
	default:
		return record.TransactionCallbacks{}
	}
	return txhooks.New(hooks, sql.ErrTxDone)
}

// Transaction starts a database/sql transaction and returns a result only
// after commit. Use Savepoint to nest work inside an existing Tx.
func Transaction[T any](ctx context.Context, db *sql.DB, run func(*Tx) (T, error)) (T, error) {
	return TransactionTx(ctx, db, nil, run)
}

// TransactionTx accepts the transaction options supported by the driver.
func TransactionTx[T any](ctx context.Context, db *sql.DB, opts *sql.TxOptions, run func(*Tx) (T, error)) (result T, err error) {
	var zero T
	conn, err := db.Conn(ctx)
	if err != nil {
		return zero, err
	}
	defer conn.Close()
	// Keep rollback synchronous on cancellation. Release the reserved
	// connection before callbacks, even for pools with one connection.
	raw, err := conn.BeginTx(context.WithoutCancel(ctx), opts)
	if err != nil {
		return zero, err
	}
	tx := &Tx{native: raw, sequence: new(uint64)}
	defer func() {
		if tx.closed {
			return
		}
		tx.closed = true
		undo := raw.Rollback()
		conn.Close()
		if undo == nil {
			tx.hooks.Rollback()
		} else {
			tx.hooks.Close()
			err = errors.Join(err, undo)
		}
	}()
	result, err = run(tx)
	if err != nil {
		return zero, err
	}
	if tx.rollbackOnly != nil {
		return zero, tx.rollbackOnly
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if err := tx.hooks.Flush(ctx, tx); err != nil {
		return zero, err
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	err = raw.Commit()
	tx.closed = true
	conn.Close()
	if err != nil {
		// The SQLite driver rolls back a deferred FK rejection. Other
		// commit errors may have an unknown outcome.
		const foreignKeyConstraint = 787 // SQLITE_CONSTRAINT_FOREIGNKEY
		var sqliteError interface{ Code() int }
		if errors.As(err, &sqliteError) && sqliteError.Code() == foreignKeyConstraint {
			tx.hooks.Rollback()
		} else {
			tx.hooks.Close()
		}
		return zero, err
	}
	tx.hooks.Commit()
	return result, nil
}

// Savepoint rolls back just the nested work on error. Successful release
// transfers callbacks to the parent in registration order.
func Savepoint[T any](ctx context.Context, parent *Tx, run func(*Tx) (T, error)) (result T, err error) {
	var zero T
	if parent.rollbackOnly != nil {
		return zero, parent.rollbackOnly
	}
	if parent.closed {
		return zero, sql.ErrTxDone
	}
	*parent.sequence++
	name := "grail_sp_" + strconv.FormatUint(*parent.sequence, 10)
	if _, err := parent.ExecContext(ctx, "SAVEPOINT "+name); err != nil {
		return zero, err
	}
	tx := &Tx{native: parent.native, sequence: parent.sequence, hooks: parent.hooks.Child()}
	defer func() {
		if tx.closed {
			return
		}
		tx.closed = true
		cleanup := context.WithoutCancel(ctx)
		_, undoErr := tx.native.ExecContext(cleanup, "ROLLBACK TO "+name)
		if undoErr == nil {
			_, undoErr = tx.native.ExecContext(cleanup, "RELEASE "+name)
		}
		if undoErr != nil {
			parent.rollbackOnly = undoErr
			tx.hooks.Close()
			err = errors.Join(err, undoErr)
			return
		}
		tx.hooks.Rollback()
	}()
	result, err = run(tx)
	if err != nil {
		return zero, err
	}
	if tx.rollbackOnly != nil {
		return zero, tx.rollbackOnly
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if _, err := tx.ExecContext(ctx, "RELEASE "+name); err != nil {
		return zero, err
	}
	tx.closed = true
	tx.hooks.Commit()
	return result, nil
}
