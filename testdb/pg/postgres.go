// Package pgtest provisions PostgreSQL databases and rollback transactions for tests.
// Their sessions use UTC unless the URL names a time zone. Each pool holds at most four
// connections unless the URL sets pool_max_conns.
package pgtest

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/pgzone"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/testdb/internal/querylog"
)

// Fresh creates a random database on the server at adminURL with your migrations and drops it
// at cleanup. Use a direct PostgreSQL URL for a test role with CREATEDB on a dedicated test
// server.
//
// The migrations run once. Fresh keeps the result on the server as a template, copies it for
// each test, and replaces it when the migrations change. So whatever a migration reads, such as
// the time, is the same in every copy. To run them for a test, call Fresh without sources and
// use a migrate.Runner.
func Fresh(t testing.TB, adminURL string, sources ...fs.FS) *pgxpool.Pool {
	t.Helper()
	return testdb.Fresh(t, adminURL, sources...)
}

// Tx starts a transaction on a dedicated connection to an existing,
// migrated test database. Cleanup rolls back the transaction and closes the
// connection. Pass the transaction to each request. Do not commit it.
// PostgreSQL sequences still advance. Use Fresh for tests that need to
// commit or observe changes from a second connection.
func Tx(t testing.TB, testURL string) pgx.Tx {
	t.Helper()
	if strings.TrimSpace(testURL) == "" {
		t.Fatal("testdb: supply a migrated PostgreSQL test database URL")
	}
	ctx := t.Context()
	pool, err := pgxpool.ParseConfig(testURL)
	if err != nil {
		t.Fatal("testdb: invalid PostgreSQL test database URL")
	}
	config := pool.ConnConfig
	pgzone.UTC(config.RuntimeParams)
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if closeErr := conn.Close(cleanup); closeErr != nil {
			t.Error(closeErr)
		}
	})
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testdb.Rollback(t, tx) })
	return tx
}

// Fixture seeds one private database owned by parent. Call the
// returned function in subtests to clone its committed rows. Release all
// connections before seed returns and return immutable values such as IDs.
func Fixture[T any](parent testing.TB, adminURL string, seed func(testing.TB, *pgxpool.Pool) T, sources ...fs.FS) func(testing.TB) (*pgxpool.Pool, T) {
	parent.Helper()
	db := Fresh(parent, adminURL, sources...)
	name := db.Config().ConnConfig.Database
	value := seed(parent, db)
	db.Close()
	var clones sync.Mutex
	return func(t testing.TB) (*pgxpool.Pool, T) {
		t.Helper()
		clones.Lock()
		defer clones.Unlock()
		return testdb.Clone(t, adminURL, name), value
	}
}

// Plan returns the lines of EXPLAIN without running the statement.
func Plan(t testing.TB, db pg.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.Query(t.Context(), "EXPLAIN "+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}

// QueryCount drains the statement log, optionally checking a query budget.
type QueryCount = querylog.Count

type statementLog struct{ querylog.Log }

// Queries opens a separate pool. The returned function checks the
// maximum number of calls since the last check and resets the count. It
// prints SQL without bound arguments on failure. Counts Query, QueryRow,
// Exec, transaction commands and individual batch results, excluding COPY.
func Queries(t testing.TB, db *pgxpool.Pool) (*pgxpool.Pool, QueryCount) {
	t.Helper()
	log := new(statementLog)
	config := db.Config()
	config.ConnConfig.Tracer = log
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool, querylog.Counter(t, log.Take)
}

// Template returns a function that calls Fresh with these migrations.
func Template(_ testing.TB, adminURL string, sources ...fs.FS) func(testing.TB) *pgxpool.Pool {
	return func(t testing.TB) *pgxpool.Pool { t.Helper(); return Fresh(t, adminURL, sources...) }
}

// ReadPlan captures one typed Query or QueryRow and explains it.
func ReadPlan(t testing.TB, db pg.DB, read func(pg.DB) error) string {
	t.Helper()
	probe := &postgresProbe{stop: errors.New("captured query")}
	if err := read(probe); !errors.Is(err, probe.stop) || probe.calls != 1 {
		t.Fatalf("expected a single read, got %d calls and error %v", probe.calls, err)
	}
	return Plan(t, db, probe.query, probe.args...)
}

type postgresProbe struct {
	stop  error
	query string
	args  []any
	calls int
}

func (p *postgresProbe) Query(ctx context.Context, q string, args ...any) (pgx.Rows, error) {
	p.calls++
	p.query, p.args = q, args
	return nil, p.stop
}
func (p *postgresProbe) QueryRow(ctx context.Context, q string, args ...any) pgx.Row {
	p.calls++
	p.query, p.args = q, args
	return p
}
func (p *postgresProbe) Scan(...any) error { return p.stop }

func (log *statementLog) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	log.Add(data.SQL)
	return ctx
}

func (*statementLog) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (*statementLog) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	return ctx
}

func (log *statementLog) TraceBatchQuery(_ context.Context, _ *pgx.Conn, data pgx.TraceBatchQueryData) {
	log.Add(data.SQL)
}

func (*statementLog) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData) {}

func (p *postgresProbe) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	p.calls++
	return pgconn.CommandTag{}, errors.New("testdb: read plan cannot execute a write")
}

func (p *postgresProbe) Begin(context.Context) (pgx.Tx, error) {
	p.calls++
	return nil, errors.New("testdb: read plan cannot start a transaction")
}
