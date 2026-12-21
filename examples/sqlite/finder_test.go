package sqlite

import (
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/mbriggs/grail/arel"
	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

// Use the fixture order directly so a mistake shared by All and the finders
// cannot change both the expected page and the result.
func TestFinderPageContract(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	ids := []int64{2, 1, 3} // Black, Green, Mug
	for offset := 0; offset <= len(ids)+1; offset++ {
		rest := ids[min(offset, len(ids)):]
		for limit := 0; limit <= len(ids)+1; limit++ {
			page := rest[:min(limit, len(rest))]
			q := p.Order(p.Name.Asc()).Offset(offset).Limit(limit)
			for n := 0; n <= len(ids)+1; n++ {
				size := min(n, len(page))
				head, err := record.RelationOf(q).FirstN(ctx, db, n)
				checkPageIDs(t, head, err, page[:size])
				tail, err := record.RelationOf(q).LastN(ctx, db, n)
				checkPageIDs(t, tail, err, page[len(page)-size:])
			}
			rows, err := q.Limit(len(ids)).All(ctx, db)
			checkPageIDs(t, rows, err, rest)
		}
	}
}

func checkPageIDs(t *testing.T, rows []inv.Product, err error, want []int64) {
	t.Helper()
	got := make([]int64, len(rows))
	for i := range rows {
		got[i] = rows[i].ID
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %v (%v), want %v", got, err, want)
	}
}

func TestWarehouseFinders(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	w := inv.Warehouses
	if _, err := record.RelationOf(w).Preload(w.Placements).Sole(ctx, db); !errors.Is(err, record.ErrTooManyRows) || len(db.binds) != 1 {
		t.Fatal(err, db.binds)
	}
	if _, err := w.Where(w.Region.Eq("gb")).Sole(ctx, db); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	first, err := w.First(ctx, db)
	if err != nil || first.Region != "CA" || first.Code != "A" {
		t.Fatal(first, err)
	}
	last, err := record.RelationOf(w).Preload(w.Placements).Last(ctx, db)
	if err != nil || last.Region != "US" || last.Code != "B" || len(last.Placements) != 1 || last.Placements[0].Warehouse != last {
		t.Fatal(last, err)
	}
	only, err := w.Where(w.Region.Eq("us")).Sole(ctx, db)
	if err != nil || only.Region != "US" {
		t.Fatal(only, err)
	}
	db.binds = nil
	tail, err := record.RelationOf(w).Offset(1).LastN(ctx, db, 3)
	if err != nil || len(tail) != 2 || tail[0].Region != "CA" || tail[0].Code != "B" || tail[1].Region != "US" {
		t.Fatal(tail, err)
	}
	// The outer LIMIT restricts transfer after the inner OFFSET. The
	// complete collated key also orders the page in the outer query.
	if !slices.Equal(db.binds, []int{2}) {
		t.Fatal(db.binds)
	}
	pageLast, err := w.As("stock").Limit(2).Last(ctx, db)
	if err != nil || pageLast.Region != "CA" || pageLast.Code != "B" {
		t.Fatal(pageLast, err)
	}
	penultimate, err := record.RelationOf(w).Nth(ctx, db, -2)
	if err != nil || penultimate.Region != "CA" || penultimate.Code != "B" {
		t.Fatal(penultimate, err)
	}
	p := inv.Products
	// Explicit NULL placement must reverse with the direction.
	q := p.Order(p.CategoryID.Asc().NullsLast(), p.ID.Desc())
	rows, err := record.RelationOf(q).LastN(ctx, db, 2)
	if err != nil || len(rows) != 2 || rows[0].ID != 1 || rows[1].ID != 3 {
		t.Fatal(rows, err)
	}
	got, err := q.Take(ctx, db)
	if err != nil || got.ID != 2 {
		t.Fatal(got, err)
	}
	if _, err := p.Limit(0).Last(ctx, db); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := record.RelationOf(p).Offset(1).Limit(1).Nth(ctx, db, 1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}

func TestWarehouseMembership(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	w := inv.Warehouses
	page := record.RelationOf(w).As("stock").Order(w.Region.Asc(), w.Code.Asc()).Offset(1).Limit(1).Preload(w.Placements)
	for _, tc := range []struct {
		region, code string
		want         bool
	}{
		{"ca", "B", true}, {"CA", "b", false}, {"CA", "A", false}, {"US", "B", false},
	} {
		candidate := inv.Warehouse{Region: tc.region, Code: tc.code}
		if ok, err := page.Contains(ctx, db, candidate); err != nil || ok != tc.want {
			t.Fatal(candidate, ok, err)
		}
	}
	if ok, err := record.RelationOf(w).Limit(0).Contains(ctx, nil, inv.Warehouse{}); err != nil || ok {
		t.Fatal(ok, err)
	}
}

func TestFindManyWarehouses(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	w := inv.Warehouses
	a, b, c := inv.Warehouses.Key("us", "B"), inv.Warehouses.Key("CA", "A"), inv.Warehouses.Key("ca", "B")
	// A user join can expose the same column names as SQLite's VALUES table.
	other := record.RelationOf(w).Query().As("_Grail_Keys").Project(arel.Count[*inv.Warehouse]().As("column1"))
	joined := w.As("depots").Join(arel.JoinOn[*inv.Warehouse](other))
	rows, err := record.RelationOf(joined).Preload(w.Placements).FindMany(ctx, db, a, b, a, c)
	if err != nil || len(rows) != 3 || rows[0].Region != "US" || rows[1].Code != "A" || rows[2].Code != "B" || len(rows[0].Placements) != 1 || rows[0].Placements[0].Warehouse != &rows[0] {
		t.Fatal(rows, err)
	}
	if len(db.binds) != 2 || db.binds[0] != 6 {
		t.Fatal(db.binds)
	}
	db.binds = nil
	missing := inv.Warehouses.Key("CA", "a")
	if missingRows, findErr := record.RelationOf(w).Preload(w.Placements).FindMany(ctx, db, a, missing); !errors.Is(findErr, sql.ErrNoRows) || missingRows != nil || len(db.binds) != 1 {
		t.Fatal(missingRows, findErr, db.binds)
	}
	rows, err = record.RelationOf(w).Order(w.Region.Asc(), w.Code.Asc()).Offset(1).Limit(1).FindMany(ctx, db, a, b, c)
	if err != nil || len(rows) != 1 || rows[0].Region != "CA" || rows[0].Code != "B" {
		t.Fatal(rows, err)
	}
	rows, err = record.RelationOf(w).Offset(1).Limit(1).FindMany(ctx, db, missing, b, c)
	if err != nil || len(rows) != 1 || rows[0].Code != "A" {
		t.Fatal(rows, err)
	}
	if rows, err := record.RelationOf(w).FindMany(ctx, nil); err != nil || rows == nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if _, err := record.RelationOf(w).FindMany(ctx, nil, record.Key[inv.Warehouse]{}); err == nil {
		t.Fatal("incomplete key")
	}
}

func TestFindManyBatches(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	if _, err := db.ExecContext(ctx, `WITH RECURSIVE numbers(n) AS (
 SELECT 1 UNION ALL SELECT n+1 FROM numbers WHERE n<451
 ) INSERT INTO warehouses SELECT 'DE', CAST(n AS TEXT) FROM numbers`); err != nil {
		t.Fatal(err)
	}
	var keys []record.Key[inv.Warehouse]
	for i := 451; i > 0; i-- {
		keys = append(keys, inv.Warehouses.Key("de", strconv.Itoa(i)))
	}
	keys = append(keys, keys[0])
	rows, err := record.RelationOf(inv.Warehouses).FindMany(ctx, db, keys...)
	if err != nil || len(rows) != 451 || !slices.Equal(db.binds, []int{900, 2}) {
		t.Fatal(len(rows), db.binds, err)
	}
	for i, row := range rows {
		if row.Code != strconv.Itoa(451-i) {
			t.Fatal(i, row)
		}
	}
	db.binds = nil
	rows, err = record.RelationOf(inv.Warehouses).Where(inv.Warehouses.Region.Eq("DE")).FindMany(ctx, db, keys...)
	if err != nil || !slices.Equal(db.binds, []int{899, 5}) || len(rows) != 451 || rows[449].Code != "2" || rows[450].Code != "1" {
		t.Fatal("scoped composite lookup", len(rows), db.binds, err)
	}
	db.binds = nil
	rows, err = record.RelationOf(inv.Warehouses).Order(inv.Warehouses.Code.Asc()).Limit(1).FindMany(ctx, db, keys...)
	if err != nil || len(rows) != 1 || rows[0].Code != "1" || len(db.binds) != 1 {
		t.Fatal(rows, db.binds, err)
	}
	keys[450] = inv.Warehouses.Key("de", "missing")
	if rows, err = record.RelationOf(inv.Warehouses).Preload(inv.Warehouses.Placements).FindMany(ctx, db, keys...); !errors.Is(err, sql.ErrNoRows) || rows != nil {
		t.Fatal(rows, err)
	}
}

func TestGroupedMembership(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p, c := inv.Products, inv.Categories
	// SQLite permits bare columns. Each product alone fails HAVING, so
	// the candidate filter must stay outside the group.
	group := record.RelationOf(p).GroupBy(arel.NumberOf(p.CategoryID)).Having(arel.Count[*inv.Product]().Gt(1))
	rows, err := group.All(ctx, db)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	for _, id := range []int64{1, 2, 3} {
		hit, containsErr := group.Contains(ctx, db, inv.Product{ID: id})
		if containsErr != nil || hit != (id == rows[0].ID) {
			t.Fatal("grouped membership", id, rows[0].ID, hit, containsErr)
		}
	}
	categories := record.RelationOf(c).Join(c.Products.Join("products")).GroupBy(arel.NumberOf(c.ID)).Having(arel.Count[*inv.Category]().Gt(1))
	db.binds = nil
	found, err := categories.Preload(c.Products).FindMany(ctx, db, inv.Categories.Key(2))
	if err != nil || len(found) != 1 || len(found[0].Products) != 2 || found[0].Products[0].Category != &found[0] || len(db.binds) != 2 {
		t.Fatal(found, db.binds, err)
	}
	if _, err := group.Where(p.ID.Eq(1)).DeleteAll(ctx, db); err == nil {
		t.Fatal("grouped delete accepted")
	}
}

func TestGroupedWrites(t *testing.T) {
	ctx, db := catalog(t)
	p, w := inv.Products, inv.Warehouses
	for _, q := range []record.Relation[inv.Product]{
		record.RelationOf(p).GroupBy(arel.NumberOf(p.ID)),
		record.RelationOf(p).GroupBy(arel.ColumnOf(p.Name)).Where(p.ID.Eq(1)),
		record.RelationOf(p).GroupBy(arel.NumberOf(p.ID).Expr()).Where(p.ID.Eq(1)),
		record.RelationOf(p).GroupBy(arel.NumberOf(p.ID)).Distinct().Where(p.ID.Eq(1)),
	} {
		if _, err := q.DeleteAll(ctx, nil); err == nil {
			t.Fatal("unsafe grouped delete")
		}
		if _, err := q.UpdateAll(ctx, nil, p.InventoryCount.Set(0)); err == nil {
			t.Fatal("unsafe grouped update")
		}
	}
	if _, err := record.RelationOf(w).GroupBy(arel.ColumnOf(w.Code)).Where(w.Code.Eq("B")).DeleteAll(ctx, nil); err == nil {
		t.Fatal("partial key")
	}
	n, err := record.RelationOf(w).GroupBy(arel.ColumnOf(w.Code), arel.ColumnOf(w.Region)).Where(w.Code.Eq("B")).Order(w.Region.Desc()).Offset(1).Limit(1).DeleteAll(ctx, db)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	rows, err := w.Order(w.Region.Asc()).All(ctx, db)
	if err != nil || len(rows) != 2 || rows[0].Code != "A" || rows[1].Region != "US" {
		t.Fatal(rows, err)
	}
	n, err = record.RelationOf(p).GroupBy(arel.NumberOf(p.ID)).Having(arel.Count[*inv.Product]().Eq(1)).Order(p.ID.Asc()).Offset(1).Limit(1).UpdateAll(ctx, db, p.InventoryCount.Set(11))
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	got, err := p.Order(p.ID.Asc()).All(ctx, db)
	if err != nil || len(got) != 3 || got[0].InventoryCount != 4 || got[1].InventoryCount != 11 || got[2].InventoryCount != 0 {
		t.Fatal(got, err)
	}
}

func BenchmarkCategoryFinder(b *testing.B) {
	ctx, db := catalog(b)
	c := inv.Categories
	for _, tc := range []struct {
		name     string
		products int
	}{{"plain", 0}, {"inverse", 2}} {
		b.Run(tc.name, func(b *testing.B) {
			q := record.RelationOf(c).Where(c.ID.Eq(2))
			if tc.products > 0 {
				q = q.Preload(c.Products)
			}
			b.ReportAllocs()
			for b.Loop() {
				cat, err := q.First(ctx, sqlite.Wrap(db.DB))
				if err != nil || cat.ID != 2 || len(cat.Products) != tc.products {
					b.Fatal(cat, err)
				}
				for i := range cat.Products {
					if cat.Products[i].Category != cat {
						b.Fatal("lost category inverse")
					}
				}
			}
		})
	}
}

// The warehouse key uses NOCASE for the region. Two different requests
// can refer to the same warehouse, each with exactly two placements.
func TestGroupedWarehouseKeys(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	w := inv.Warehouses
	grouped := record.RelationOf(w).Join(w.Placements.Join("stock")).GroupBy(arel.ColumnOf(w.Region), arel.ColumnOf(w.Code))
	placements := arel.Count[*inv.Warehouse]()
	two := grouped.Having(placements.Eq(2))
	upper, lower := w.Key("CA", "A"), w.Key("ca", "A")
	for _, key := range []record.Key[inv.Warehouse]{upper, lower} {
		if rows, err := two.FindMany(ctx, db, key); err != nil || len(rows) != 1 {
			t.Fatal(rows, err)
		}
	}
	db.binds = nil
	rows, err := two.Preload(w.Placements).FindMany(ctx, db, upper, lower, upper)
	if err != nil || len(rows) != 2 || !slices.Equal(db.binds, []int{5, 2}) {
		t.Fatal(rows, err, db.binds)
	}
	for _, row := range rows {
		if row.Region != "CA" || row.Code != "A" || len(row.Placements) != 2 || row.Placements[0].Warehouse != &rows[0] {
			t.Fatal(row)
		}
	}
	page := grouped.Order(w.Region.Asc(), w.Code.Asc()).Limit(1)
	if rows, err := page.Having(placements.Eq(4)).FindMany(ctx, db, upper, lower); !errors.Is(err, sql.ErrNoRows) || rows != nil {
		t.Fatal("combined unrelated request positions", rows, err)
	}
	if rows, err := page.Having(placements.Eq(2)).Offset(1).FindMany(ctx, db, upper, lower); err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
}

func TestWarehouseRegionGroup(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	w := inv.Warehouses
	// Both Canadian warehouses belong to one region. The finder must not
	// split that group by code just to satisfy two requested positions.
	q := record.RelationOf(w).GroupBy(arel.ColumnOf(w.Region)).Having(arel.Count[*inv.Warehouse]().Eq(1))
	if rows, err := q.FindMany(ctx, db, w.Key("CA", "A"), w.Key("CA", "B")); !errors.Is(err, sql.ErrNoRows) || rows != nil {
		t.Fatal(rows, err)
	}
}

func TestDuplicateWarehouseMatches(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	w := inv.Warehouses
	a, b := w.Key("CA", "A"), w.Key("CA", "B")
	// A has two placements. Filter out B so the row count still looks right.
	expanded := w.Join(w.Placements.Join("stock")).Where(w.Code.Eq("A"))
	for _, scope := range []record.Relation[inv.Warehouse]{record.RelationOf(expanded), record.RelationOf(expanded.Order(w.Code.Asc()))} {
		db.binds = nil
		rows, err := scope.Preload(w.Placements).FindMany(ctx, db, a, b)
		if !errors.Is(err, record.ErrTooManyRows) || rows != nil || len(db.binds) != 1 {
			t.Fatal(rows, err, db.binds)
		}
		db.binds = nil
		rows, err = scope.Distinct().Preload(w.Placements).FindMany(ctx, db, a, b)
		if !errors.Is(err, sql.ErrNoRows) || rows != nil || len(db.binds) != 1 {
			t.Fatal(rows, err, db.binds)
		}
	}
}

func TestNativeStockRevision(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	match := arel.Raw[*inv.Product, bool]([]string{"name IN (SELECT value FROM json_each(", "))"}, `["Green","Green"]`)
	q := p.Where(match.Eq(true))
	// A projection with plausible identity and lock version is still a report.
	report, err := record.Scan(ctx, db, record.RelationOf(q).Query().Project(arel.NumberOf(p.ID), arel.ColumnOf(p.Name), arel.NumberOf(p.LockVersion)), func(r *inv.Product) []any {
		return []any{&r.ID, &r.Name, &r.LockVersion}
	})
	if err != nil || len(report) != 1 || report[0].Name != "Green" {
		t.Fatal(report, err)
	}
	if _, updateStockErr := UpdateStock(ctx, db.DB, report[0], 5); updateStockErr == nil {
		t.Fatal("saved a partial product")
	}
	row, err := q.Sole(ctx, db)
	if err != nil || row.InventoryCount != 4 || len(db.binds) != 2 {
		t.Fatal(row, db.binds, err)
	}
	saved, err := UpdateStock(ctx, db.DB, *row, 5)
	if err != nil || saved.ID != row.ID || saved.InventoryCount != 5 || saved.LockVersion != 1 {
		t.Fatal(saved, err)
	}
	if _, err := UpdateStock(ctx, db.DB, *row, 6); !errors.Is(err, record.ErrStale) {
		t.Fatal("stale update", err)
	}
	var broadcasts int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM grail_cable_messages").Scan(&broadcasts); err != nil || broadcasts != 1 {
		t.Fatal(broadcasts, err)
	}
}
