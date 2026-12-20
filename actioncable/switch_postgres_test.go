//go:build !grail_sqlite

package actioncable_test

import (
	"testing"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/testdb"
)

func postgresSwitch(t *testing.T, root string) {
	switchTrace(t, root, cable.Postgres{DB: testdb.Postgres(t, cable.Migrations())})
}
