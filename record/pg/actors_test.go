package pg_test

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/mbriggs/grail/internal/sim"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	engine "github.com/mbriggs/grail/record/internal/core"
	pgdb "github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
	appdb "github.com/mbriggs/grail/testdb"
)

func TestConcurrentFindOrCreate(t *testing.T) {
	testcases.RunEngines(t, func(t *testing.T) {
		db := testdb.Postgres(t)
		if _, err := db.Exec(t.Context(), shipmentsDDL); err != nil {
			t.Fatal(err)
		}
		contendShipment(t, pgdb.Wrap(db), record.NewTable(shipments()))
	}, func(t *testing.T) {
		db := appdb.SQLite(t)
		if _, err := db.ExecContext(t.Context(), shipmentsDDL); err != nil {
			t.Fatal(err)
		}
		contendShipment(t, sqlite.Wrap(db), sqliteTable(shipments()))
	})
}

func contendShipment[D, E any](t *testing.T, db D, table engine.Store[shipment, D, E]) {
	t.Helper()
	var winners atomic.Int32
	actors := sim.Actors{
		Do: func(ctx context.Context, s sim.Step) error {
			id := int64(s.Round + 1)
			lookup := record.Lookup[shipment]{Match: table.Collection.Where(number.Eq(id)).CreateWith(label.Set("shared"))}
			row, created, err := table.FindOrCreate(ctx, db, lookup)
			if err != nil {
				return err
			}
			if row.Number != id || row.Label != "shared" {
				return fmt.Errorf("inconsistent shipment %+v", row)
			}
			if created {
				winners.Add(1)
			}
			return nil
		},
		Invariant: func(_ context.Context, _ int) error {
			if n := winners.Swap(0); n != 1 {
				return fmt.Errorf("%d creators for one key", n)
			}
			return nil
		}}
	if err := actors.Replay(t.Context(), 6, 3); err != nil {
		t.Fatal(err)
	}
}
