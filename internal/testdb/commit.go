package testdb

import (
	"database/sql"
	"io"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/sqlitefile"
)

// LostPostgresCommit creates a serial pool and drops the first COMMIT
// acknowledgement. Cleanup requires a real reply and a discarded connection.
func LostPostgresCommit(t testing.TB, db *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	cfg := db.Config()
	cfg.MaxConns = 1
	fault := &CommandFault{Prefix: "commit", Drop: DropNextReply(cfg.ConnConfig)}
	cfg.ConnConfig.Tracer = fault
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	t.Cleanup(func() { fault.Check(t) })
	return pool
}

// LostSQLiteCommit withholds the first successful commit on a separate
// handle. The transaction still reaches SQLite and remains durable.
func LostSQLiteCommit(t testing.TB, db *sql.DB, path string) *sql.DB {
	t.Helper()
	dsn, err := sqlitefile.ApplicationDSN(path, false)
	if err != nil {
		t.Fatal(err)
	}
	var lost atomic.Bool
	worker := sql.OpenDB(SQLiteReplies{Base: db.Driver(), DSN: dsn, Commit: func(commitErr error) error {
		if commitErr == nil && lost.CompareAndSwap(false, true) {
			return io.ErrUnexpectedEOF
		}
		return commitErr
	}})
	worker.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if err := worker.Close(); err != nil {
			t.Error(err)
		}
		if !lost.Load() {
			t.Error("did not intercept a successful SQLite commit")
		}
	})
	return worker
}
