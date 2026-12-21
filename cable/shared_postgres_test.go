//go:build !grail_sqlite

package cable

import (
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
	_ "modernc.org/sqlite"
)

func postgresShared(t *testing.T) {
	db := testdb.Postgres(t, Migrations())
	exerciseShared(t, Postgres{DB: pg.Wrap(db)})
	if _, err := db.Exec(t.Context(), "INSERT INTO grail_cable.topics VALUES ('history', $1)", historyStart); err != nil {
		t.Fatal(err)
	}
	exerciseReplay(t, Postgres{DB: pg.Wrap(db)})
}
