// Package pgproxy puts a freezable proxy in front of a test database.
package pgproxy

import (
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testcases"
)

// Open opens a second pool to the same database, whose connections a test can freeze.
// The caller closes it.
func Open(t testing.TB, db *pgxpool.Pool, change func(*pgxpool.Config)) (*pgxpool.Pool, *testcases.Proxy) {
	t.Helper()
	cfg := db.Config()
	host, port := cfg.ConnConfig.Host, cfg.ConnConfig.Port
	target := fmt.Sprintf("%s:%d", host, port)
	if host[0] == '/' {
		target = fmt.Sprintf("%s/.s.PGSQL.%d", host, port)
	}
	proxy := testcases.NewProxy(t, target)
	cfg.ConnConfig.Host, cfg.ConnConfig.Port = "127.0.0.1", proxy.Port()
	cfg.ConnConfig.Fallbacks = nil
	if change != nil {
		change(cfg)
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return pool, proxy
}
