package record_test

import (
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	pgtest "github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

func TestPing(t *testing.T) {
	t.Parallel()
	if err := record.Ping(t.Context(), nil); err == nil {
		t.Error("no database answered")
	}
	testcases.RunEngines(t, func(t *testing.T) {
		pool := pgtest.Postgres(t)
		if err := record.Ping(t.Context(), pg.Wrap(pool)); err != nil {
			t.Error(err)
		}
		pool.Close()
		if err := record.Ping(t.Context(), pg.Wrap(pool)); err == nil {
			t.Error("a closed pool answered")
		}
	}, func(t *testing.T) {
		db := testdb.SQLite(t)
		if err := record.Ping(t.Context(), sqlite.Wrap(db)); err != nil {
			t.Error(err)
		}
		if err := db.Close(); err != nil {
			t.Error(err)
		}
		if err := record.Ping(t.Context(), sqlite.Wrap(db)); err == nil {
			t.Error("a closed database answered")
		}
	})
}
