package pg

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/internal/txhooks"
)

func callbacks(db DB) record.TransactionCallbacks {
	var hooks *txhooks.Hooks
	if tx, ok := db.(*transaction); ok {
		hooks = &tx.hooks
	} else if root, err := rootHandle(db); !root || err != nil {
		return record.TransactionCallbacks{}
	}
	return txhooks.NewScope(hooks, pgx.ErrTxClosed)
}

// A wrapper embedding DB may hide a native pgx.Tx. Only infer a
// top-level transaction from a known pool or idle connection.
func rootHandle(db any) (bool, error) {
	var conn *pgx.Conn
	switch db := db.(type) {
	case *pgxpool.Pool:
		if db == nil {
			return false, record.ErrUnmanagedTransaction
		}
		return true, nil
	case *pgx.Conn:
		conn = db
	case *pgxpool.Conn:
		if db == nil {
			return false, record.ErrUnmanagedTransaction
		}
		conn = db.Conn()
	default:
		return false, nil
	}
	if conn == nil || conn.IsClosed() || conn.PgConn().TxStatus() != 'I' {
		return false, record.ErrUnmanagedTransaction
	}
	return true, nil
}

// Keep tracking savepoints opened through pgx.BeginFunc as well as those
// created by Transaction. A release never runs commit callbacks itself.
type transaction struct {
	pgx.Tx
	hooks      txhooks.Hooks
	committing bool // The server may have been asked to commit.
}

// errEnded marks the failed rollback of a savepoint whose whole transaction is over.
type errEnded struct{ error }

func (e errEnded) Unwrap() error { return e.error }

// closed reports a lost connection. pgx also closes it when a statement is canceled.
// The server then undoes any transaction that it wasn't asked to commit.
func (tx *transaction) closed() bool {
	conn := tx.Conn()
	return conn != nil && conn.IsClosed()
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

func (tx *transaction) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return tx.Tx.Exec(ctx, sql, instants(args)...)
}

func (tx *transaction) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return tx.Tx.Query(ctx, sql, instants(args)...)
}

func (tx *transaction) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return tx.Tx.QueryRow(ctx, sql, instants(args)...)
}

func (tx *transaction) Commit(ctx context.Context) error {
	// pgx closes a nested handle even when RELEASE fails. Roll back an
	// aborted savepoint while the handle can still recover its parent.
	nested := tx.hooks.Nested()
	if conn := tx.Conn(); nested && conn != nil && !conn.IsClosed() && conn.PgConn().TxStatus() == 'E' {
		if err := tx.Rollback(ctx); err != nil {
			return err
		}
		return pgx.ErrTxCommitRollback
	}

	if err := tx.hooks.CommitError(); err != nil {
		return err
	}
	tx.committing = !nested
	err := tx.Tx.Commit(ctx)
	var server *pgconn.PgError
	switch {
	case err == nil:
		tx.hooks.Commit()
	case nested && tx.closed():
		tx.hooks.End(err)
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
	// Look first. A connection lost during ROLLBACK leaves the outcome to the server too,
	// but the caller has to hear that it was never confirmed.
	ended := !tx.committing && !tx.hooks.Closed() && tx.closed()
	err := tx.Tx.Rollback(ctx) // This also gives a lost connection back to its pool.
	switch {
	case err == nil || ended && !tx.hooks.Nested():
		tx.hooks.Rollback()
		return nil
	case ended:
		tx.hooks.End(err)
		return errEnded{err}
	}
	tx.hooks.Fail(err)
	return err
}

// Beginner accepts explicit PostgreSQL transaction options on a connection or pool.
// A savepoint cannot change its enclosing transaction's isolation level.
type Beginner interface {
	BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
}

// Transaction runs a managed outer transaction with explicit pgx options.
// Use record.Transaction with Wrap for default options or nested savepoints.
func Transaction[T any](ctx context.Context, db Beginner, opts pgx.TxOptions, run func(pgx.Tx) (T, error)) (T, error) {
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
			//nolint:errorlint // Only this savepoint's own rollback can say so.
			if ended, ok := undo.(errEnded); ok {
				err = errtree.Ended(err, ended.error)
			} else {
				err = &record.RollbackError{OpErr: err, RollbackErr: undo}
			}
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
