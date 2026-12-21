package upgrade_test

import (
	"database/sql"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
)

type queueStats = admin.Stats

func queueAdmin(q job.Queue[string]) job.Queue[string] { return q }

var openSQLite = sqlite.OpenPool

func postgresDB(db pg.DB) record.DB { return pg.Wrap(db) }
func sqliteDB(db *sql.DB) record.DB { return sqlite.Wrap(db) }

func postgresTx(tx pgx.Tx) record.Tx { return pg.WrapTx(tx) }
