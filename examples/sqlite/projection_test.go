package sqlite

import (
	"database/sql"
	"errors"
	"slices"
	"testing"

	"github.com/mbriggs/grail/arel"
	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/record"
)

func TestProductProjections(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	q := record.RelationOf(p).Where(p.Name.Glob("*")).Order(p.ID.Asc()).Preload(p.Category)
	type entry struct {
		Category *int64
		Label    string
		Stock    int64
	}
	projection := arel.SelectInto(q,
		arel.Into(arel.TextColumn[*inv.Product](p.Name.Name()).Lower(), func(e *entry) *string { return &e.Label }),
		arel.IntoNull(arel.NumberOf(p.CategoryID), func(e *entry) **int64 { return &e.Category }),
		arel.Into(arel.NumberOf(p.InventoryCount).Add(1), func(e *entry) *int64 { return &e.Stock }))
	rows, err := record.Pluck(ctx, db, projection)
	if err != nil || len(rows) != 3 || rows[0].Label != "green" || rows[0].Stock != 5 || rows[0].Category == nil || *rows[0].Category != 2 || rows[2].Category != nil || len(db.binds) != 1 {
		t.Fatal(rows, db.binds, err)
	}
	first, err := record.Pick(ctx, db, projection)
	if err != nil || first.Label != "green" || first.Stock != 5 {
		t.Fatal(first, err)
	}
	names, err := record.Pluck(ctx, db, p.Name.SelectFrom(q.Offset(1)))
	if err != nil || !slices.Equal(names, []string{"Black", "Mug"}) {
		t.Fatal(names, err)
	}
	ids, err := record.PluckNull(ctx, db, p.CategoryID.SelectFrom(p.Distinct().Order(p.CategoryID.Asc())))
	if err != nil || len(ids) != 2 || ids[0] != nil || *ids[1] != 2 {
		t.Fatal(ids, err)
	}
	if v, err := record.PickNull(ctx, db, p.CategoryID.SelectFrom(q.Offset(2))); v != nil || err != nil {
		t.Fatal(v, err)
	}
	if _, err := record.Pick(ctx, db, p.CategoryID.SelectFrom(q.Offset(2))); err == nil {
		t.Fatal("scanned NULL into int64")
	}
	if _, err := record.PickNull(ctx, db, p.CategoryID.SelectFrom(q.Limit(0))); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := record.Pick(ctx, db, p.ID.SelectFrom(q.Offset(3))); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if v, err := record.PickNull(ctx, db, arel.NumberOf(p.InventoryCount).Sum().SelectFrom(p.Where(p.ID.In()))); v != nil || err != nil {
		t.Fatal(v, err)
	}
}
