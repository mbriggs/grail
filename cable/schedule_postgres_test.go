//go:build !grail_sqlite

package cable_test

import (
	"testing"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func postgresCursor(t *testing.T) logStore {
	return cable.Postgres{DB: pg.Wrap(testdb.Postgres(t, cable.Migrations()))}
}
