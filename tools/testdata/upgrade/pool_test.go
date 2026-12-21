package upgrade_test

import (
	"io/fs"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
	"github.com/mbriggs/grail/record/pg"
)

// This file is linked only into the candidate's pool test. Earlier
// releases did not expose the read-only Check API.
func TestPooledHistory(t *testing.T) {
	ctx := t.Context()
	runner := migrate.Runner{Connect: migratepg.Connect, URL: os.Getenv("GRAIL_UPGRADE_URL"), Sources: []fs.FS{scripts(t)}}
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
	if err := migrate.Check(ctx, pg.Open(db), scripts(t)); err != nil {
		t.Fatal(err)
	}
}
