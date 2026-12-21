package record

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/record/core"
	"github.com/mbriggs/grail/record/internal/txhooks"
)

// RollbackError indicates failed transaction cleanup. Inspect OpErr for
// diagnostics. Only RollbackErr participates in errors.Is and errors.As.
type RollbackError = errtree.RollbackError

// ErrUnmanagedTransaction means the caller owns a transaction whose
// final outcome Grail cannot observe.
var ErrUnmanagedTransaction = core.ErrUnmanagedTransaction

// AfterCommit calls f after the outermost commit, or immediately outside
// a transaction. Pass the handle received from Transaction or TransactionTx.
// A panic propagates after commit and stops subsequent callbacks.
func AfterCommit(db DB, f func()) error { return Callbacks(db).AfterCommit(f) }

// AfterRollback calls f on rollback of this savepoint or any enclosing
// transaction. Outside a transaction it does nothing.
func AfterRollback(db DB, f func()) error { return Callbacks(db).AfterRollback(f) }

// TransactionCallbacks represents a managed transaction or an idle handle.
type TransactionCallbacks = core.TransactionCallbacks

// Callbacks selects the callbacks for an explicit PostgreSQL handle.
func Callbacks(db DB) TransactionCallbacks {
	var hooks *txhooks.Hooks
	if tx, ok := db.(*transaction); ok {
		hooks = &tx.hooks
	} else if root, err := rootHandle(db); !root || err != nil {
		return TransactionCallbacks{}
	}
	return txhooks.New(hooks, pgx.ErrTxClosed)
}

// AfterAllTransactionsCommit runs f once after all supplied transactions
// commit. A rollback prevents delivery. See [core.AfterAllTransactionsCommit].
func AfterAllTransactionsCommit(f func(), scopes ...TransactionCallbacks) error {
	return core.AfterAllTransactionsCommit(f, scopes...)
}

// A wrapper embedding DB may hide a native pgx.Tx. Only infer a
// top-level transaction from a known pool or idle connection.
func rootHandle(db any) (bool, error) {
	var conn *pgx.Conn
	switch db := db.(type) {
	case *pgxpool.Pool:
		if db == nil {
			return false, ErrUnmanagedTransaction
		}
		return true, nil
	case *pgx.Conn:
		conn = db
	case *pgxpool.Conn:
		if db == nil {
			return false, ErrUnmanagedTransaction
		}
		conn = db.Conn()
	default:
		return false, nil
	}
	if conn == nil || conn.IsClosed() || conn.PgConn().TxStatus() != 'I' {
		return false, ErrUnmanagedTransaction
	}
	return true, nil
}

// Keep tracking savepoints opened through pgx.BeginFunc as well as those
// created by Transaction. A release never runs commit callbacks itself.
type transaction struct {
	pgx.Tx
	hooks txhooks.Hooks
}

func (tx *transaction) Begin(ctx context.Context) (pgx.Tx, error) {
	sp, err := tx.Tx.Begin(ctx)
	if err != nil {
		return nil, err
	}
	child := &transaction{Tx: sp, hooks: tx.hooks.Child()}
	nested := child.hooks.Nested()
	assert.That(nested, "record: savepoint lost parent hooks")
	return child, nil
}

func (tx *transaction) Commit(ctx context.Context) error {
	// pgx closes a nested handle even when RELEASE fails. Roll back an
	// aborted savepoint while the handle can still recover its parent.
	nested := tx.hooks.Nested()
	if nested && tx.Conn().PgConn().TxStatus() == 'E' {
		if err := tx.Rollback(ctx); err != nil {
			return err
		}
		return pgx.ErrTxCommitRollback
	}

	if err := tx.hooks.CommitError(); err != nil {
		return err
	}
	err := tx.Tx.Commit(ctx)
	var server *pgconn.PgError
	switch {
	case err == nil:
		tx.hooks.Commit()
	case nested:
		// pgx has closed the savepoint even if RELEASE never reached
		// the server. Its writes could still commit with the parent.
		tx.hooks.Fail(err)
	case errors.Is(err, pgx.ErrTxCommitRollback) || errors.As(err, &server) && server.SeverityUnlocalized == "ERROR" && server.Code != "40003":
		tx.hooks.Rollback()
	default:
		tx.hooks.Close()
	}
	return err
}

func (tx *transaction) Rollback(ctx context.Context) error {
	err := tx.Tx.Rollback(ctx)
	if err == nil {
		tx.hooks.Rollback()
	} else {
		tx.hooks.Fail(err)
	}
	return err
}

// Transaction returns the result only after commit or savepoint release.
// A failed savepoint release or rollback prevents the immediate managed
// parent from committing, even if run handles the error. With a native pgx
// transaction the caller owns that rollback and callbacks cannot be tracked.
func Transaction[T any](ctx context.Context, db DB, run func(pgx.Tx) (T, error)) (T, error) {
	return runTransaction(ctx, db, db.Begin, run)
}

// TransactionFunc is Transaction for work that returns only an error.
func TransactionFunc(ctx context.Context, db DB, run func(pgx.Tx) error) error {
	_, err := Transaction(ctx, db, func(tx pgx.Tx) (struct{}, error) { return struct{}{}, run(tx) })
	return err
}

// Beginner accepts explicit PostgreSQL transaction options on a connection or pool.
// A savepoint cannot change its enclosing transaction's isolation level.
type Beginner interface {
	BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
}

func TransactionTx[T any](ctx context.Context, db Beginner, opts pgx.TxOptions, run func(pgx.Tx) (T, error)) (T, error) {
	return runTransaction(ctx, db, func(ctx context.Context) (pgx.Tx, error) { return db.BeginTx(ctx, opts) }, run)
}

func runTransaction[T any](ctx context.Context, db any, begin func(context.Context) (pgx.Tx, error), run func(pgx.Tx) (T, error)) (result T, err error) {
	var zero T
	root, err := rootHandle(db)
	if err != nil {
		return zero, err
	}
	tx, err := begin(ctx)
	if err != nil {
		return zero, err
	}
	// A decorator may forward Pool.Begin or Pool.BeginTx unchanged.
	// pgxpool returns *pgxpool.Tx only for the outer transaction. Its
	// Begin returns a savepoint, which must never get independent hooks.
	_, pooled := tx.(*pgxpool.Tx)
	if root || pooled {
		tx = &transaction{Tx: tx}
	}
	done := false
	defer func() {
		if done {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if undo := tx.Rollback(cleanup); undo != nil && !errors.Is(undo, pgx.ErrTxClosed) {
			err = &RollbackError{OpErr: err, RollbackErr: undo}
		}
	}()
	result, err = run(tx)
	if err != nil {
		return zero, err
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if err := tx.Commit(ctx); err != nil {
		return zero, err
	}
	done = true
	return result, nil
}
