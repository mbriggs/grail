//go:build !grail_sqlite

package cable

import (
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
	_ "modernc.org/sqlite"
)

func postgresEncrypted(t *testing.T) {
	db := testdb.Postgres(t, Migrations())
	exerciseEncryption(t, Postgres{DB: pg.Wrap(db)})
}
