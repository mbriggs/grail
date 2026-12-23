//go:build ignore

package upgrade_test

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/job"
	queues "github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

type queueStats = job.Stats

func queueAdmin(q job.Queue[string]) job.Admin { return q.Admin() }

var openSQLite = sqlite.Open

func postgresDB(db record.DB) record.DB { return db }
func sqliteDB(db *sql.DB) *sql.DB       { return db }

func postgresTx(tx pgx.Tx) pgx.Tx { return tx }

func postgresCache(db record.DB) cache.Postgres { return cache.Postgres{DB: db} }
func sqliteCache(db *sql.DB) cache.SQLite       { return cache.SQLite{DB: db} }

func migrationRunner(url string, scripts fs.FS) migrate.Runner {
	return migrate.Runner{URL: url, Sources: []fs.FS{scripts}}
}

func jobPool(pool *pgxpool.Pool) *pgxpool.Pool { return pool }

type postgresLog = cable.Postgres
type sqliteLog = cable.SQLite

type sqliteQueue = queues.Queue[string]
type sqliteRunner = queues.Runner[string]

var (
	sqliteSelect        = queues.Select
	sqliteJobMigrations = queues.Migrations
	sqliteTransaction   = sqlite.TransactionFunc
)

func retryFailure(ctx context.Context, db *sql.DB, queue sqliteQueue, failure queues.Failure) error {
	ok, err := queue.Retry(ctx, sqliteDB(db), failure.FailureID)
	if err != nil || !ok {
		return fmt.Errorf("retried=%t: %v", ok, err)
	}
	return nil
}
