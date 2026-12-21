//go:build !grail_sqlite

package actioncable_test

import (
	"testing"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func postgresSwitch(t *testing.T, root string) {
	switchTrace(t, root, cable.Postgres{DB: pg.Wrap(testdb.Postgres(t, cable.Migrations()))})
}
