package upgrade_test

import (
	"io/fs"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/migrate"
)

// This file is linked only into the candidate's pool test. Earlier
// releases did not expose the read-only CheckPostgres API.
func TestPooledHistory(t *testing.T) {
	ctx := t.Context()
	runner := migrate.Runner{URL: os.Getenv("GRAIL_UPGRADE_URL"), Sources: []fs.FS{scripts(t)}}
	if err := runner.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(os.Getenv("GRAIL_UPGRADE_POOL"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeCacheDescribe
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate.CheckPostgres(ctx, db, scripts(t)); err != nil {
		t.Fatal(err)
	}
}
