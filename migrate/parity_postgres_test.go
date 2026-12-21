package migrate_test

import (
	"testing"

	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
)

func postgresMigration(t *testing.T) {
	url, conn := database(t)
	lock := func(acquire bool) {
		stmt := "SELECT pg_advisory_unlock_all()"
		if acquire {
			stmt = "SELECT pg_advisory_lock(715230441995)"
		}
		_, err := conn.Exec(t.Context(), stmt)
		must(t, err)
	}
	migrationParity(t, migrate.Runner{Connect: migratepg.Connect, URL: url, Environment: "test"}, lock, func(dst ...any) error {
		return conn.QueryRow(t.Context(), restartState).Scan(dst...)
	})
}
