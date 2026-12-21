package testdb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

// SQLiteQueries opens a separate pool on the same SQLite test file.
// Pass the pool to the application. Calling the returned function takes
// the count since the previous call and resets it to zero. Cleanup closes
// the pool. Use the original pool for setup and independent checks.
//
// Counts driver calls for queries and executions (including prepared
// statements), begin, commit and rollback. One SQL script counts once.
// Preparation, connection setup and trigger bodies are excluded. The count
// includes failed calls and all goroutines using the returned pool.
// Requires the modernc.org/sqlite driver registered by the application.
func SQLiteQueries(t testing.TB, db *sql.DB) (*sql.DB, QueryCount) {
	t.Helper()
	pool, take := SQLiteStatements(t, db)
	return pool, queryCount(t, take)
}

// QueryCount drains the statement log. Supply one optional maximum to
// enforce a budget and print the statements when it is exceeded.
type QueryCount func(maxQueries ...int) int64

func queryCount(t testing.TB, take func() []string) QueryCount {
	return func(maxQueries ...int) int64 {
		t.Helper()
		if len(maxQueries) > 1 {
			t.Fatal("testdb: expected at most one query budget")
		}
		queries := take()
		if len(maxQueries) == 1 && len(queries) > maxQueries[0] {
			t.Errorf("testdb: %d queries exceed budget of %d\n%s", len(queries), maxQueries[0], strings.Join(queries, "\n"))
		}
		return int64(len(queries))
	}
}

// SQLiteStatements measures the same calls as SQLiteQueries. The returned
// function takes the SQL since its last call and clears the log. It records
// prepared statements at execution, omits bound values and marks driver
// transaction calls as BEGIN, COMMIT or ROLLBACK.
func SQLiteStatements(t testing.TB, db *sql.DB) (*sql.DB, func() []string) {
	t.Helper()
	log := new(statementLog)
	return sqliteObserver(t, db, log.add), log.take
}

type statementLog struct {
	queries []string
	mu      sync.Mutex
}

func (log *statementLog) add(query string) {
	log.mu.Lock()
	log.queries = append(log.queries, query)
	log.mu.Unlock()
}

func (log *statementLog) take() []string {
	log.mu.Lock()
	queries := log.queries
	log.queries = nil
	log.mu.Unlock()
	return queries
}

func sqliteObserver(t testing.TB, db *sql.DB, observe func(string)) *sql.DB {
	t.Helper()
	dsn, err := sqlitefile.ApplicationDSN(SQLitePath(t, db), false)
	if err != nil {
		t.Fatal(err)
	}
	counter := &queryCounter{base: db.Driver(), dsn: dsn, observe: observe}
	pool := sql.OpenDB(counter)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := pool.PingContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	return pool
}

type queryCounter struct {
	base    driver.Driver
	observe func(string)
	dsn     string
}

func (q *queryCounter) Driver() driver.Driver { return q.base }

func (q *queryCounter) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	conn, err := q.base.Open(q.dsn)
	if err != nil {
		return nil, err
	}
	c, ok := conn.(sqliteConn)
	if !ok {
		return nil, errors.Join(errors.New("testdb: SQLiteQueries requires modernc.org/sqlite"), conn.Close())
	}
	return countedConn{c, q.observe}, nil
}

// Keep database/sql's context-aware execution, cancellation and pool checks.
type sqliteConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.SessionResetter
	driver.Validator
}

type countedConn struct {
	sqliteConn
	observe func(string)
}

func (c countedConn) Unwrap() driver.Conn { return c.sqliteConn }

func (c countedConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.observe(query)
	return c.sqliteConn.QueryContext(ctx, query, args)
}

func (c countedConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.observe(query)
	return c.sqliteConn.ExecContext(ctx, query, args)
}

func (c countedConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	c.observe("BEGIN")
	tx, err := c.sqliteConn.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return countedTx{tx, c.observe}, nil
}

type countedTx struct {
	driver.Tx
	observe func(string)
}

func (tx countedTx) Commit() error {
	tx.observe("COMMIT")
	return tx.Tx.Commit()
}

func (tx countedTx) Rollback() error {
	tx.observe("ROLLBACK")
	return tx.Tx.Rollback()
}

type sqliteStmt interface {
	driver.Stmt
	driver.StmtExecContext
	driver.StmtQueryContext
}

type countedStmt struct {
	sqliteStmt
	observe func(string)
	query   string
}

func (c countedConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	stmt, err := c.sqliteConn.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	s, ok := stmt.(sqliteStmt)
	if !ok {
		return nil, errors.Join(errors.New("testdb: SQLiteQueries needs context-aware statements"), stmt.Close())
	}
	return countedStmt{s, c.observe, query}, nil
}

func (s countedStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	s.observe(s.query)
	return s.sqliteStmt.ExecContext(ctx, args)
}

func (s countedStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	s.observe(s.query)
	return s.sqliteStmt.QueryContext(ctx, args)
}

// SQLitePlan returns the detail lines of EXPLAIN QUERY PLAN for one SQL
// statement, in SQLite's order. Pass the same bound arguments as the query.
func SQLitePlan(t testing.TB, db sqlite.DB, query string, args ...any) string {
	t.Helper()
	lines, err := record.Collect(t.Context(), sqlite.Wrap(db), "EXPLAIN QUERY PLAN "+query, args, func(row record.Scanner) (string, error) {
		var id, parent, unused int
		var detail string
		err := row.Scan(&id, &parent, &unused, &detail)
		return detail, err
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}

// SQLiteReadPlan explains a single typed read using its actual SQL and bound
// arguments. The callback runs synchronously. No application rows are read.
func SQLiteReadPlan(t testing.TB, db sqlite.DB, read func(sqlite.DB) error) string {
	t.Helper()
	probe := &planProbe{stop: errors.New("captured query")}
	//nolint:errorlint // The probe must propagate its sentinel unchanged.
	if err := read(probe); err != probe.stop || probe.calls != 1 {
		t.Fatalf("expected a single read, got %d calls and error %v", probe.calls, err)
	}
	return SQLitePlan(t, db, probe.query, probe.args...)
}

type planProbe struct {
	stop  error
	query string
	args  []any
	calls int
}

func (p *planProbe) QueryContext(_ context.Context, query string, args ...any) (*sql.Rows, error) {
	p.calls++
	p.query, p.args = query, args
	return nil, p.stop
}
