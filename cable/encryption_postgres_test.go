//go:build !grail_sqlite

package cable

import (
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
	_ "modernc.org/sqlite"
)

func postgresEncrypted(t *testing.T) {
	db := testdb.Postgres(t, Migrations())
	exerciseEncryption(t, Postgres{DB: db})
}
