package upgrade_test

import (
	"database/sql"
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

var jobPool = pg.Open

type postgresLog = cable.Log
type sqliteLog = cable.Log
