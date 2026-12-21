package collection_test

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/internal/collection"
	"github.com/mbriggs/grail/record/sqlite"
	_ "modernc.org/sqlite"
)

func TestScanSnapshots(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(ctx, `CREATE VIEW stock AS
		SELECT 1 AS id, 9 AS quantity UNION ALL SELECT 2, 7 UNION ALL SELECT 3, 'unknown'`); err != nil {
		t.Fatal(err)
	}

	type item struct{ id, quantity int64 }
	bad := sqlite.Definition[item]{Name: "stock", Columns: []string{"id", "quantity"}}
	for _, dest := range []func(*item) []any{nil, func(row *item) []any { return []any{&row.id} }} {
		bad.Dest = dest
		if _, err = sqlite.NewTable(bad).Collection.All(ctx, db); !errors.Is(err, collection.ErrDefinition) {
			t.Fatal(err)
		}
	}
	var snapshots []*item
	scanned := 0
	stock := sqlite.NewTable(collection.Definition[item]{
		Name: "stock", View: true, Columns: []string{"id", "quantity"},
		Dest: func(row *item) []any {
			scanned++
			return []any{&row.id, &row.quantity}
		},
		Snapshot: func(row *item) { snapshots = append(snapshots, row) },
	})
	items := stock.Collection.Order(arel.Column[*item, int64]("id").Asc())
	// The third row fails conversion after two complete rows.
	rows, err := items.All(ctx, db)
	if err == nil || scanned != 3 || rows != nil || len(snapshots) != 0 {
		t.Fatalf("failed scan returned %v, %d destinations, %d snapshots, error %v", rows, scanned, len(snapshots), err)
	}
	rows, err = items.Limit(2).All(ctx, db)
	if err != nil || len(rows) != 2 || len(snapshots) != 2 {
		t.Fatal(rows, snapshots, err)
	}
	for i, want := range []item{{1, 9}, {2, 7}} {
		if snapshots[i] != &rows[i] || rows[i] != want {
			t.Fatalf("snapshot %d points to %p, row %v at %p", i, snapshots[i], rows[i], &rows[i])
		}
	}
}

func TestCompactUpdatePolicy(t *testing.T) {
	type stock struct {
		updated time.Time
		units   int64
	}
	ctx := t.Context()
	def := sqlite.Definition[stock]{Name: "stock", Keys: []string{"id"}, Writable: []string{"units", "updated"},
		Counters: []string{"units"}, Touchable: []string{"updated"}, Columns: []string{"units", "updated"},
		Dest: func(s *stock) []any { return []any{&s.units, &s.updated} }}
	units := arel.BindNumber[*stock, int64, int64, float64]("units")
	updated := arel.BindOrdered[*stock, time.Time]("updated")
	change := sqlite.Add(units, 1)
	withStamp := sqlite.TouchOptions[stock]{Columns: sqlite.Timestamps[stock]{updated}}
	stockRows := sqlite.NewTable(def)
	for _, scope := range []sqlite.Collection[stock]{nil, stockRows.Collection} {
		if _, err := stockRows.UpdateCountersWhere(ctx, nil, scope, change); err == nil {
			t.Fatal("unfiltered counter update")
		}
		if _, err := stockRows.TouchWhere(ctx, nil, scope, withStamp); err == nil {
			t.Fatal("unfiltered touch")
		}
	}
	if _, err := stockRows.TouchFields(ctx, nil, []any{1}, sqlite.TouchOptions[stock]{Columns: sqlite.Timestamps[stock]{nil}}); err == nil {
		t.Fatal("missing timestamp column")
	}
	def.View = true
	view := sqlite.NewTable(def)
	where := view.Collection.Where(units.Eq(1))
	_, adjust := view.UpdateCounters(ctx, nil, []any{1}, change)
	_, bulk := view.UpdateCountersWhere(ctx, nil, where, change)
	_, touch := view.TouchFields(ctx, nil, []any{1}, withStamp)
	_, all := view.TouchWhere(ctx, nil, where, withStamp)
	if adjust == nil || bulk == nil || touch == nil || all == nil {
		t.Fatal("allowed writes against a view", adjust, bulk, touch, all)
	}
}

func TestDefinitionStartup(t *testing.T) {
	d := collection.Definition[int]{Name: "numbers", Columns: []string{"id"}, Keys: []string{"id"}, Dest: func(i *int) []any { return []any{i} }}
	if err := d.Check(); err != nil {
		t.Fatal(err)
	}
	d.Keys[0] = "absent"
	if d.Check() == nil {
		t.Fatal("missing key")
	}
	d.Keys = nil
	d.Columns = append(d.Columns, "extra")
	if d.Check() == nil {
		t.Fatal("destination count")
	}
	d.Name = ""
	if d.Check() == nil {
		t.Fatal("missing table")
	}
}
