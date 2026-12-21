package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strconv"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/record"
	engine "github.com/mbriggs/grail/record/internal/core"
)

// RollbackError indicates failed transaction cleanup. Inspect OpErr for
// diagnostics. Only RollbackErr participates in errors.Is and errors.As.
type RollbackError = errtree.RollbackError

// Tx is a SQLite transaction or savepoint. Use it synchronously inside
// Transaction or TransactionFunc. Grail owns the commit and rollback boundaries.
type Tx struct {
	*transactionState
	hooks  engine.Hooks
	closed bool
}

// A failed ROLLBACK TO can mean SQLite already ended the transaction.
// Even a retained outer handle would then execute new SQL in autocommit.
type transactionState struct {
	rollbackOnly error
	native       *sql.Tx
	sequence     uint64
}

func (tx *Tx) check() error {
	if tx == nil || tx.closed || tx.transactionState == nil {
		return sql.ErrTxDone
	}
	return tx.rollbackOnly
}

func (tx *Tx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if err := tx.check(); err != nil {
		return nil, err
	}
	return tx.native.ExecContext(ctx, query, args...)
}

func (tx *Tx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if err := tx.check(); err != nil {
		return nil, err
	}
	return tx.native.QueryContext(ctx, query, args...)
}

// Row exposes the deferred errors and scan semantics of database/sql.Row.
type Row interface {
	Err() error
	Scan(...any) error
}

type failedRow struct{ err error }

func (r failedRow) Err() error        { return r.err }
func (r failedRow) Scan(...any) error { return r.err }

// QueryRowContext never submits SQL from a completed scope to its parent.
func (tx *Tx) QueryRowContext(ctx context.Context, query string, args ...any) Row {
	if err := tx.check(); err != nil {
		return failedRow{err}
	}
	return tx.native.QueryRowContext(ctx, query, args...)
}

// AfterCommit runs f after outer commit, or immediately for a pool.
func AfterCommit(db DB, f func()) error { return Callbacks(db).AfterCommit(f) }

// AfterCommit registers f on the outer commit. A rollback of this
// savepoint or any enclosing transaction discards f. Adapters that only
// need commit notifications can accept this method without importing sqlite.
func (tx *Tx) AfterCommit(f func()) error { return AfterCommit(tx, f) }

// AfterRollback runs f if this savepoint or an enclosing transaction rolls back.
func AfterRollback(db DB, f func()) error { return Callbacks(db).AfterRollback(f) }

// Callbacks selects a SQLite handle for [record.AfterAllTransactionsCommit].
func Callbacks(db DB) record.TransactionCallbacks {
	var hooks *engine.Hooks
	switch db := db.(type) {
	case *Tx:
		if db == nil || db.transactionState == nil {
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
	return engine.NewScope(hooks, sql.ErrTxDone)
}

// Transaction opens a transaction on *sql.DB or a savepoint on *Tx.
// Success in a nested scope remains subject to the outer commit.
// Other handles, including *sql.Tx, return record.ErrUnmanagedTransaction.
func Transaction[T any](ctx context.Context, db DB, run func(*Tx) (T, error)) (T, error) {
	switch db := db.(type) {
	case *sql.DB:
		return TransactionTx(ctx, db, nil, run)
	case *Tx:
		return savepoint(ctx, db, run)
	default:
		var zero T
		return zero, record.ErrUnmanagedTransaction
	}
}

// Snapshot runs related reads in one transaction. The first read pins
// the SQLite snapshot. SQLite query_only enforces read-only access for the
// reserved connection, including writes submitted through query methods.
func Snapshot[T any](ctx context.Context, db *sql.DB, read func(DB) (T, error)) (T, error) {
	return TransactionTx(ctx, db, &sql.TxOptions{ReadOnly: true}, func(tx *Tx) (T, error) { return read(tx) })
}

// TransactionFunc is Transaction for work that returns only an error.
func TransactionFunc(ctx context.Context, db DB, run func(*Tx) error) error {
	_, err := Transaction(ctx, db, func(tx *Tx) (struct{}, error) { return struct{}{}, run(tx) })
	return err
}

// Restore the connection policy before callbacks can acquire another connection.
func reservePolicy(ctx context.Context, conn *sql.Conn, readOnly bool) (func(*error), error) {
	var originalQueryOnly int

	if readOnly {
		if err := conn.QueryRowContext(ctx, "PRAGMA query_only").Scan(&originalQueryOnly); err != nil {
			return nil, errors.Join(err, conn.Close())
		}
	}
	released := false
	release := func(err *error) {
		if released {
			return
		}
		released = true
		if readOnly {
			_, resetErr := conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA query_only = "+strconv.Itoa(originalQueryOnly))
			if resetErr != nil {
				// Never return a connection with altered access policy to the pool.
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
				*err = errors.Join(*err, resetErr)
			}
		}
		_ = conn.Close() // Returning a reservation does not change the commit outcome.
	}

	if readOnly {
		if _, err := conn.ExecContext(ctx, "PRAGMA query_only = ON"); err != nil {
			release(&err)
			return nil, err
		}
	}
	return release, nil
}

// TransactionTx accepts the transaction options supported by the driver.
func TransactionTx[T any](ctx context.Context, db *sql.DB, opts *sql.TxOptions, run func(*Tx) (T, error)) (result T, err error) {
	var zero T
	if db == nil {
		return zero, sql.ErrConnDone
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return zero, err
	}
	release, err := reservePolicy(ctx, conn, opts != nil && opts.ReadOnly)
	if err != nil {
		return zero, err
	}
	defer release(&err)
	raw, err := conn.BeginTx(ctx, opts)
	if err != nil {
		return zero, err
	}

	tx := &Tx{transactionState: &transactionState{native: raw}}
	defer func() {
		if tx.closed {
			return
		}
		tx.closed = true
		undo := raw.Rollback()
		release(&err)
		if undo == nil || errors.Is(undo, sql.ErrTxDone) {
			tx.hooks.Rollback()
		} else {
			tx.hooks.Close()
			err = &RollbackError{OpErr: err, RollbackErr: undo}
		}
	}()
	result, err = run(tx)
	if err != nil {
		return zero, err
	}
	if tx.rollbackOnly != nil {
		return zero, tx.rollbackOnly
	}
	if cancelErr := ctx.Err(); cancelErr != nil {
		return zero, cancelErr
	}
	err = raw.Commit()
	tx.closed = true
	release(&err)
	if err != nil {
		// A joined failure can carry a foreign-key code from an unrelated
		// statement. Only a single rejection identifies the commit outcome.
		const foreignKeyConstraint = 787 // SQLITE_CONSTRAINT_FOREIGNKEY
		if constraint(err, foreignKeyConstraint, "FOREIGN KEY constraint failed") {
			tx.hooks.Rollback()
		} else {
			tx.hooks.Close()
		}
		return zero, err
	}
	tx.hooks.Commit()
	return result, nil
}

// savepoint rolls back just the nested work on error. Successful release
// transfers callbacks to the parent in registration order.
func savepoint[T any](ctx context.Context, parent *Tx, run func(*Tx) (T, error)) (result T, err error) {
	var zero T
	if err = parent.check(); err != nil {
		return zero, err
	}
	parent.sequence++
	name := "grail_sp_" + strconv.FormatUint(parent.sequence, 10)
	if _, err = parent.ExecContext(ctx, "SAVEPOINT "+name); err != nil {
		return zero, err
	}
	tx := &Tx{transactionState: parent.transactionState, hooks: parent.hooks.Child()}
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
			if parent.rollbackOnly == nil {
				parent.rollbackOnly = undoErr
			}
			tx.hooks.Close()
			err = &RollbackError{OpErr: err, RollbackErr: undoErr}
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
	if cancelErr := ctx.Err(); cancelErr != nil {
		return zero, cancelErr
	}
	nested := tx.hooks.Nested()
	assert.That(nested && tx.transactionState == parent.transactionState, "record: savepoint lost writer ownership")
	if _, err := tx.ExecContext(ctx, "RELEASE "+name); err != nil {
		return zero, err
	}
	tx.closed = true
	tx.hooks.Commit()
	return result, nil
}
