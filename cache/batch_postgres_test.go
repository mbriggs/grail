//go:build !grail_sqlite

package cache_test

import (
	"testing"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testdb"
)

func postgresBatch(t *testing.T) {
	exerciseBatch(t, cache.Postgres{DB: testdb.Postgres(t, cache.Migrations())})
}
