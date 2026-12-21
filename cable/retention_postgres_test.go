//go:build !grail_sqlite

package cable

import (
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func postgresRetention(t *testing.T) {
	ctx := t.Context()
	pool := testdb.Postgres(t, Migrations())
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testdb.RollbackContext(ctx, t, tx)
	retentionPages(t, Postgres{DB: pg.Wrap(pool)}, func() {
		_, err := tx.Exec(ctx, `SELECT position FROM grail_cable.messages WHERE (topic::int & (1 << (position::int-1))) <> 0 FOR UPDATE`)
		if err != nil {
			t.Fatal(err)
		}
	})
}
