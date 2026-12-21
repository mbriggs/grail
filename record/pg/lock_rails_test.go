package pg_test

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

// Probe the rows available to an independent writer while each join
// holds its locks. The second alias refers to a different row of the
// same table, so accidentally locking both sides is observable.
func TestRailsLockTargets(t *testing.T) {
	db, out := railsComparison(t, `
db = ActiveRecord::Base.connection
db.execute("CREATE TABLE lock_items (id integer PRIMARY KEY)")
db.execute("INSERT INTO lock_items VALUES (1),(2),(3)")
class LockItem < ActiveRecord::Base
end
probe = PG.connect(options)
q = LockItem.joins("JOIN lock_items peer ON peer.id=2").where(id: 1)
puts JSON.generate(["lock_items", "peer", "lock_items, peer"].map do |targets|
  LockItem.transaction do
    raise unless q.lock("FOR UPDATE OF #{targets} NOWAIT").pluck("lock_items.id") == [1]
    probe.exec("SELECT id FROM lock_items ORDER BY id FOR UPDATE SKIP LOCKED").column_values(0).map(&:to_i)
  end
end)
`)
	if os.Getenv("GRAIL_RAILS_ROOT") == "" {
		if _, err := db.Exec(t.Context(), `CREATE TABLE lock_items (id integer PRIMARY KEY); INSERT INTO lock_items VALUES (1),(2),(3)`); err != nil {
			t.Fatal(err)
		}
	}
	var want [][]int32
	if err := json.Unmarshal(out, &want); err != nil || len(want) != 3 {
		t.Fatal(err, string(out))
	}
	ctx := t.Context()
	probe, err := pgx.ConnectConfig(ctx, db.Config())
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.CloseContext(t, probe)
	type lockItem struct{}
	id := arel.Column[*lockItem, int32]("id")
	rows := pgRelation[lockItem]("", "lock_items")
	joined := rows.Join(sqlcore.JoinOnAs[*lockItem](rows.Query(), "peer", arel.Ref[*lockItem]("peer", id).Eq(2))).Where(id.Eq(1)).ForUpdate()
	for i, targets := range [][]string{{"lock_items"}, {"peer"}, {"lock_items", "peer"}} {
		t.Run(strings.Join(targets, "+"), func(t *testing.T) {
			tx, err := db.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer testdb.RollbackContext(ctx, t, tx)
			q := joined.LockOf(targets[0], targets[1:]...).NoWait()
			got, err := record.Pluck(ctx, pgdb.Wrap(tx), id.SelectFrom(q))
			if err != nil || !slices.Equal(got, []int32{1}) {
				t.Fatal(got, err)
			}
			available, err := record.Pluck(ctx, pgdb.Wrap(probe), id.SelectFrom(rows.Order(id.Asc()).ForUpdate().SkipLocked()))
			if err != nil || !slices.Equal(available, want[i]) {
				t.Fatal(targets, available, want[i], err)
			}
		})
	}
}
