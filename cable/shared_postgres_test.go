//go:build !grail_sqlite

package cable

import (
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
	_ "modernc.org/sqlite"
)

func postgresShared(t *testing.T) {
	db := testdb.Postgres(t, Migrations())
	exerciseShared(t, Postgres{DB: db})
	if _, err := db.Exec(t.Context(), "INSERT INTO grail_cable.topics VALUES ('history', $1)", historyStart); err != nil {
		t.Fatal(err)
	}
	exerciseReplay(t, Postgres{DB: db})
}
