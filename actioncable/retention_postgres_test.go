package actioncable_test

import (
	"testing"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func postgresRetention(t *testing.T) {
	db := testdb.Postgres(t, cable.Migrations())
	exerciseRemoteRetention(t, cable.Log{DB: pg.Wrap(db)}, func(n *int, topic *string) error {
		return db.QueryRow(t.Context(), "SELECT count(*),min(topic) FROM grail_cable.topics").Scan(n, topic)
	})
}
