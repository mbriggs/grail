package testdb

import (
	"context"
	"io/fs"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
)

// PostgresFixture seeds one private database owned by parent. Call the
// returned function in subtests to clone its committed rows. Release all
// connections before seed returns and return immutable values such as IDs.
func PostgresFixture[T any](parent testing.TB, adminURL string, seed func(testing.TB, *pgxpool.Pool) T, sources ...fs.FS) func(testing.TB) (*pgxpool.Pool, T) {
	parent.Helper()
	db := Postgres(parent, adminURL, sources...)
	name := db.Config().ConnConfig.Database
	value := seed(parent, db)
	db.Close()
	return func(t testing.TB) (*pgxpool.Pool, T) {
		t.Helper()
		return testdb.Clone(t, adminURL, name), value
	}
}

// PostgresPlan returns the lines of EXPLAIN without running the statement.
func PostgresPlan(t testing.TB, db record.DB, query string, args ...any) string {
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

// PostgresQueries opens a separate pool. The returned function checks the
// maximum number of calls since the last check and resets the count. It
// prints SQL without bound arguments on failure. Counts Query, QueryRow,
// Exec, transaction commands and individual batch results, excluding COPY.
func PostgresQueries(t testing.TB, db *pgxpool.Pool) (*pgxpool.Pool, func(maxQueries int) int) {
	t.Helper()
	log := new(postgresLog)
	config := db.Config()
	config.ConnConfig.Tracer = log
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool, func(maxQueries int) int {
		t.Helper()
		log.mu.Lock()
		queries := log.queries
		log.queries = nil
		log.mu.Unlock()
		if len(queries) > maxQueries {
			t.Errorf("testdb: %d queries exceed budget of %d\n%s", len(queries), maxQueries, strings.Join(queries, "\n"))
		}
		return len(queries)
	}
}

type postgresLog struct {
	queries []string
	mu      sync.Mutex
}

func (log *postgresLog) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	log.mu.Lock()
	log.queries = append(log.queries, data.SQL)
	log.mu.Unlock()
	return ctx
}

func (*postgresLog) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (*postgresLog) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	return ctx
}

func (log *postgresLog) TraceBatchQuery(_ context.Context, _ *pgx.Conn, data pgx.TraceBatchQueryData) {
	log.mu.Lock()
	log.queries = append(log.queries, data.SQL)
	log.mu.Unlock()
}

func (*postgresLog) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData) {}
