//go:build !grail_sqlite

package cable_test

import (
	"testing"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/testdb"
)

func postgresCursor(t *testing.T) logStore {
	return cable.Postgres{DB: testdb.Postgres(t, cable.Migrations())}
}
