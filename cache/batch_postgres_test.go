package cache_test

import (
	"testing"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func postgresBatch(t *testing.T) {
	exerciseBatch(t, cache.Store{DB: pg.Wrap(testdb.Postgres(t, cache.Migrations()))})
}
