package actioncable_test

import (
	"testing"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func postgresReplay(t *testing.T, bundle string) {
	replay(t, bundle, cable.Log{DB: pg.Wrap(testdb.Postgres(t, cable.Migrations()))})
}
