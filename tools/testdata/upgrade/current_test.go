package upgrade_test

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
)

type queueStats = job.Stats

func queueAdmin(q job.Queue[string]) job.Queue[string] { return q }

var openSQLite = sqlite.OpenPool

func postgresDB(db pg.DB) record.DB { return pg.Wrap(db) }
func sqliteDB(db *sql.DB) record.DB { return sqlite.Wrap(db) }

func postgresTx(tx pgx.Tx) record.Tx { return pg.WrapTx(tx) }

func postgresCache(db pg.DB) cache.Store { return cache.Store{DB: pg.Wrap(db)} }
func sqliteCache(db *sql.DB) cache.Store { return cache.Store{DB: sqlite.Wrap(db)} }

func migrationRunner(url string, scripts fs.FS) migrate.Runner {
	return migrate.Runner{Connect: migratepg.Connect, URL: url, Sources: []fs.FS{scripts}}
}

var jobPool = pg.Wrap

type postgresLog = cable.Log
type sqliteLog = cable.Log

type sqliteQueue = job.Queue[string]
type sqliteRunner = job.Runner[string]

var (
	sqliteSelect        = job.Select
	sqliteJobMigrations = job.SQLiteMigrations
)

func sqliteTransaction(ctx context.Context, db *sql.DB, run func(*sqlite.Tx) error) error {
	return sqlite.Wrap(db).Transaction(ctx, func(tx record.Tx) error { return run(tx.(*sqlite.Tx)) })
}

func retryFailure(ctx context.Context, db *sql.DB, queue sqliteQueue, failure job.Failure) error {
	n, err := queue.Retry(ctx, sqliteDB(db), failure.ID)
	if err != nil || n != 1 {
		return fmt.Errorf("retried=%d: %v", n, err)
	}
	return nil
}
