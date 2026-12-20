//go:build !grail_sqlite

package actioncable_test

import (
	"testing"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/testdb"
)

func postgresReplay(t *testing.T, bundle string) {
	replay(t, bundle, cable.Postgres{DB: testdb.Postgres(t, cable.Migrations())})
}
