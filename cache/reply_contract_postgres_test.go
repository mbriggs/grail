//go:build !grail_sqlite

package cache_test

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testdb"
)

func postgresConditional(t *testing.T) {
	db := testdb.Postgres(t, cache.Migrations())
	cfg := db.Config().ConnConfig
	cfg.DefaultQueryExecMode = pgx.QueryExecModeExec
	drop := testdb.DropNextReply(cfg)
	conn, err := pgx.ConnectConfig(t.Context(), cfg)
	check(t, err)
	defer func() { _ = conn.Close(t.Context()) }()
	drop.Store(true)
	checkConditionalWrite(t, cache.Postgres{DB: conn}.Local(), cache.Postgres{DB: db}.Local())
	if drop.Load() || !conn.IsClosed() {
		t.Fatal("missing connection loss")
	}
}
