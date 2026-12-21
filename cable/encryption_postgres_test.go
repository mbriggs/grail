package cable

import (
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
	_ "modernc.org/sqlite"
)

func postgresEncrypted(t *testing.T) {
	db := testdb.Postgres(t, Migrations())
	exerciseEncryption(t, Log{DB: pg.Wrap(db)})
}
