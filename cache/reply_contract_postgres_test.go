package cache_test

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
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
	checkConditionalWrite(t, cache.Store{DB: pg.Wrap(conn)}.Local(), cache.Store{DB: pg.Wrap(db)}.Local())
	if drop.Load() || !conn.IsClosed() {
		t.Fatal("missing connection loss")
	}
}
