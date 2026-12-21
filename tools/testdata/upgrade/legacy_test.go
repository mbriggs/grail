//go:build ignore

package upgrade_test

import (
	"database/sql"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

type queueStats = job.Stats

func queueAdmin(q job.Queue[string]) job.Admin { return q.Admin() }

var openSQLite = sqlite.Open

func postgresDB(db record.DB) record.DB { return db }
func sqliteDB(db *sql.DB) *sql.DB       { return db }

func postgresTx(tx pgx.Tx) pgx.Tx { return tx }
