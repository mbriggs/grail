package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

// Only the product side opts in to placement writes.
var (
	_ record.Links[inv.Product, inv.Placement, inv.Warehouse]   = inv.Products.WarehousesThroughPlacements
	_ record.Through[inv.Warehouse, inv.Placement, inv.Product] = inv.Warehouses.ProductsThroughPlacements
)

type recordDB = record.DB

type countedDB struct {
	recordDB
	*sql.DB
	binds []int
}

func (db *countedDB) Query(ctx context.Context, query string, args ...any) (record.Rows, error) {
	db.binds = append(db.binds, len(args))
	return db.recordDB.Query(ctx, query, args...)
}

func (db *countedDB) Exec(ctx context.Context, query string, args ...any) (int64, error) {
	return db.recordDB.Exec(ctx, query, args...)
}

// Migrate the empty schema once. Each catalog and photo test gets its own file.
var shopDatabase = testdb.SQLiteTemplate(migrations)

func catalog(t testing.TB) (context.Context, *countedDB) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	db := shopDatabase(t)
	_, err := db.ExecContext(ctx, `
 INSERT INTO categories VALUES (1,NULL,'Food'),(2,1,'Tea'),(3,NULL,'Books');
 INSERT INTO products(name, inventory_count, created_at, updated_at, category_id)
 VALUES ('Green',4,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,2),
 ('Black',5,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,2),
 ('Mug',0,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,NULL);
 INSERT INTO warehouses VALUES ('CA','A'),('US','B'),('CA','B');
 INSERT INTO placements(product_id,region,warehouse_code,aisle)
 VALUES (1,'ca','A','4'),(1,'US','B','1'),(2,'CA','A','2');`)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, &countedDB{DB: db, recordDB: sqlite.Wrap(db)}
}

func BenchmarkPlacementScope(b *testing.B) {
	ctx, db := catalog(b)
	owner := inv.Warehouse{Region: "CA", Code: "A"}
	b.ReportAllocs()
	for b.Loop() {
		rows, err := inv.Warehouses.Placements.For(&owner).All(ctx, sqlite.Wrap(db.DB))
		if err != nil || len(rows) != 2 {
			b.Fatal(rows, err)
		}
	}
}

func TestSQLiteDuplicateOwners(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p, c := inv.Products, inv.Categories
	parent := int64(1)
	owners := []inv.Category{{ID: 2, ParentID: &parent}, {ID: 3}, {ID: 2, ParentID: &parent}}
	if err := record.Preload(ctx, db, owners, c.Products.Preload(p.Category.Preload(c.Parent))); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(db.binds, []int{2, 1}) || len(owners[1].Products) != 0 {
		t.Fatal("duplicate owner transfers", db.binds)
	}
	for _, i := range []int{0, 2} {
		if len(owners[i].Products) != 2 {
			t.Fatal("missing products", i)
		}
		for _, product := range owners[i].Products {
			if product.Category != &owners[0] || product.Category.Parent == nil || product.Category.Parent.Name != "Food" {
				t.Fatal("duplicate owner inverse", i)
			}
		}
	}
}

// The final scope chooses the visible inverse. Reusing the owner after
// a filtered load must restore its exact address without another query.
func TestInverseScopeHistories(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p, c := inv.Products, inv.Categories
	paths := []record.Preloader[inv.Product]{p.Category, p.Category.None(), p.Category.Where(c.ID.Eq(2))}
	for trace := range 27 {
		var steps []record.Preloader[inv.Product]
		last, queries := -1, 1
		for n := trace; len(steps) < 3; n /= 3 {
			op := n % 3
			if op == 2 && last != op {
				queries++
			}
			steps = append(steps, paths[op])
			last = op
		}
		for _, direct := range []bool{false, true} {
			db.binds = nil
			owners := []inv.Category{{ID: 2}, {ID: 2}}
			edge := c.Products.Preload(steps...)
			if direct {
				rows, err := edge.For(&owners[0]).All(ctx, db)
				if err != nil {
					t.Fatal(err)
				}
				owners[0].Products = rows
				owners = owners[:1]
			} else if err := record.Preload(ctx, db, owners, edge); err != nil {
				t.Fatal(err)
			}
			if len(db.binds) != queries {
				t.Fatalf("trace %03d direct %t got %v, want %d queries", trace, direct, db.binds, queries)
			}
			for _, owner := range owners {
				if len(owner.Products) != 2 {
					t.Fatal(owner)
				}
				for _, product := range owner.Products {
					got := product.Category
					if last == 0 && got != &owners[0] || last == 1 && got != nil || last == 2 && (got == nil || got == &owners[0] || got.Name != "Tea") {
						t.Errorf("trace %d direct %t final scope %d got %p, owner %p", trace, direct, last, got, &owners[0])
						break
					}
				}
			}
		}
	}
}

func TestSQLitePreload(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p, c := inv.Products, inv.Categories
	rows, err := record.RelationOf(p).Order(p.ID.Asc()).Preload(p.Category.Preload(c.Parent)).All(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0].Category == nil || rows[0].Category != rows[1].Category || rows[0].Category.Parent == nil || rows[0].Category.Parent.Name != "Food" || rows[2].Category != nil {
		t.Fatal(rows)
	}
	if !slices.Equal(db.binds, []int{0, 1, 1}) {
		t.Fatal(db.binds)
	}
	db.binds = nil
	cats, err := record.RelationOf(c).Order(c.ID.Asc()).Preload(c.Products.Order(p.ID.Desc()).Preload(p.Category)).All(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(db.binds, []int{0, 3}) || cats[0].Products == nil || len(cats[0].Products) != 0 || len(cats[1].Products) != 2 || cats[1].Products[0].ID != 2 || cats[1].Products[0].Category != &cats[1] {
		t.Fatal(cats, db.binds)
	}
	cat, err := record.RelationOf(c).Where(c.ID.Eq(1)).Preload(c.Categories.Preload(c.Parent)).First(ctx, db)
	if err != nil || len(cat.Categories) != 1 || cat.Categories[0].Parent != cat {
		t.Fatal(cat, err)
	}
	child, err := c.Categories.For(cat).First(ctx, db)
	if err != nil || child.Parent != cat {
		t.Fatal(child, err)
	}
	if err := record.Preload(ctx, db, cats, c.Products.Preload(p.Category.Where(c.ID.Eq(3)))); err != nil || cats[1].Products[0].Category != nil {
		t.Fatal("filtered inverse", err)
	}
	if ok, err := p.Category.For(&rows[2]).Exists(ctx, db); err != nil || ok {
		t.Fatal(ok, err)
	}
}

func TestSQLiteBatchBoundaries(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	owners := make([]inv.Warehouse, 452)
	for i := range owners {
		owners[i] = inv.Warehouse{Region: "unmatched", Code: string(rune(i + 100))}
	}
	owners[0] = inv.Warehouse{Region: "CA", Code: "A"}
	owners[450] = inv.Warehouse{Region: "US", Code: "B"}
	owners[451] = owners[0]
	if err := record.Preload(ctx, db, owners, inv.Warehouses.Placements); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(db.binds, []int{900, 2}) || len(owners[0].Placements) != 2 || len(owners[450].Placements) != 1 || len(owners[451].Placements) != 2 || owners[450].Placements[0].Warehouse != &owners[450] {
		t.Fatal(db.binds, owners[0], owners[450])
	}
	db.binds = nil
	scope := inv.Placements.Aisle.Ne("unknown")
	if err := record.Preload(ctx, db, owners, inv.Warehouses.Placements.Where(scope, scope)); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(db.binds, []int{899, 5}) || len(owners[0].Placements) != 2 || len(owners[450].Placements) != 1 || owners[450].Placements[0].Warehouse != &owners[450] {
		t.Fatal("scoped composite preload", db.binds)
	}
}

func TestSQLitePreloadExhausted(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	owners := []inv.Warehouse{{Region: "CA", Code: "A"}}
	// This scope leaves only one free variable for a two-part key.
	path := inv.Warehouses.Placements.Where(inv.Placements.Aisle.In(make([]string, 32765)...))
	if err := record.Preload(ctx, db, owners, path); err == nil || len(db.binds) != 0 || owners[0].Placements != nil {
		t.Fatal("expected failure before querying or assigning", err, db.binds)
	}
}

func TestSQLiteThroughBindBudget(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	owners := make([]inv.Product, 900)
	for i := range owners {
		owners[i].ID = int64(i + 10)
	}
	owners[897].ID = 1
	owners[898].ID = 2
	owners[899].ID = 1
	path := inv.Products.WarehousesThroughPlacements.WhereThrough(inv.Placements.Aisle.Ne("4")).Where(inv.Warehouses.Code.Ne("missing"))
	if err := record.Preload(ctx, db, owners, path); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(db.binds, []int{900, 3}) {
		t.Fatal(db.binds)
	}
	want := [...]string{"B", "A", "B"}
	for i, owner := range owners[897:] {
		code := want[i]
		rows := owner.WarehousesThroughPlacements
		if len(rows) != 1 || rows[0].Code != code {
			t.Fatal(i, rows)
		}
	}
}

func TestSQLiteThrough(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p, w, l := inv.Products, inv.Warehouses, inv.Placements
	path := p.WarehousesThroughPlacements
	scoped := path.WhereThrough(l.Aisle.Gt("1")).Where(w.Region.Eq("ca")).OrderThrough(l.Aisle.Asc())
	rows, err := record.RelationOf(p).Order(p.ID.Asc()).Preload(scoped.Preload(w.Placements)).All(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || len(rows[0].WarehousesThroughPlacements) != 1 || len(rows[1].WarehousesThroughPlacements) != 1 || len(rows[0].WarehousesThroughPlacements[0].Placements) != 2 || len(rows[2].WarehousesThroughPlacements) != 0 {
		t.Fatal(rows)
	}
	got, err := p.Join(scoped.Join("stocked")).Distinct().Count(ctx, db)
	if err != nil || got != 2 {
		t.Fatal(got, err)
	}
	targets, err := path.OrderThrough(l.Aisle.Asc()).For(&rows[0]).All(ctx, db)
	if err != nil || len(targets) != 2 || targets[0].Code != "B" {
		t.Fatal(targets, err)
	}
	all, err := record.RelationOf(w).Order(w.Region.Asc(), w.Code.Asc()).Preload(w.ProductsThroughPlacements.Distinct()).All(ctx, db)
	if err != nil || len(all) != 3 || len(all[0].ProductsThroughPlacements) != 2 || len(all[1].ProductsThroughPlacements) != 0 || len(all[2].ProductsThroughPlacements) != 1 {
		t.Fatal(all, err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Rollback(t, tx)
	link, err := path.CreateLink(ctx, sqlite.Wrap(tx), rows[2], all[1], l.Aisle.Set("7"))
	if err != nil || link.ProductID != 3 || link.Region != "CA" || link.WarehouseCode != "B" {
		t.Fatal(link, err)
	}
	if n, deleteLinksErr := path.DeleteLinks(ctx, sqlite.Wrap(tx), rows[2], all[1]); deleteLinksErr != nil || n != 1 {
		t.Fatal(n, deleteLinksErr)
	}
	_, err = tx.ExecContext(ctx, "DROP INDEX product_at_warehouse; INSERT INTO placements(product_id,region,warehouse_code,aisle) VALUES(1,'CA','A','9')")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := path.DeleteLinks(ctx, sqlite.Wrap(tx), rows[0], all[0]); !errors.Is(err, record.ErrTooManyRows) || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := path.For(&rows[0]).Count(ctx, sqlite.Wrap(tx)); err != nil || n != 3 {
		t.Fatal(n, err)
	}
}

func TestSQLiteLinkCardinality(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	path := inv.Products.WarehousesThroughPlacements
	product := inv.Product{ID: 1}
	warehouse := inv.Warehouse{Region: "CA", Code: "A"}
	if _, err := db.ExecContext(ctx, "DROP INDEX product_at_warehouse; INSERT INTO placements(product_id,region,warehouse_code,aisle) VALUES(1,'CA','A','9')"); err != nil {
		t.Fatal(err)
	}
	if n, err := path.DeleteLinks(ctx, db, product, warehouse); !errors.Is(err, record.ErrTooManyRows) || n != 0 {
		t.Errorf("ambiguous pair: %d, %v", n, err)
	}
	if n, err := path.For(&product).Count(ctx, db); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	_, err := sqlite.Transaction(ctx, db.DB, func(tx *sqlite.Tx) (int, error) {
		if n, err := path.DeleteLinks(ctx, tx, product, warehouse); !errors.Is(err, record.ErrTooManyRows) || n != 0 {
			t.Errorf("ambiguous pair in transaction: %d, %v", n, err)
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM placements WHERE aisle='9'")
		return 0, err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []int64{1, 0} {
		if n, err := path.DeleteLinks(ctx, db, product, warehouse); err != nil || n != want {
			t.Fatalf("got %d, %v, want %d", n, err, want)
		}
	}
}

func TestSQLiteCorrelatedAssociationCounts(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	c, p := inv.Categories, inv.Products
	for _, alias := range []string{"categories", "CATEGORIES", "Products", "owner"} {
		owners := c.As(alias).Order(c.ID.Asc())
		children, err := record.Pluck(ctx, db, c.Categories.CountExpr().SelectFrom(record.RelationOf(owners)))
		if err != nil || !slices.Equal(children, []int64{1, 0, 0}) {
			t.Fatalf("%s children %v: %v", alias, children, err)
		}
		products, err := record.Pluck(ctx, db, c.Products.CountExpr().SelectFrom(record.RelationOf(owners)))
		if err != nil || !slices.Equal(products, []int64{0, 2, 0}) {
			t.Fatalf("%s products %v: %v", alias, products, err)
		}
	}
	links := p.WarehousesThroughPlacements.CountExpr()
	// SQLite does not fold the Kelvin sign to ASCII k.
	counts, err := record.Pluck(ctx, db, links.SelectFrom(record.RelationOf(p.As("_grail_linK").Order(p.ID.Asc()))))
	if err != nil || !slices.Equal(counts, []int64{2, 1, 0}) {
		t.Fatalf("warehouse counts %v: %v", counts, err)
	}
	for _, alias := range []string{"_grail_link", "_GRAIL_LINK"} {
		if _, err := record.Pluck(ctx, db, links.SelectFrom(record.RelationOf(p.As(alias)))); err == nil {
			t.Fatalf("accepted shadowed link alias %q", alias)
		}
	}
}

func TestSQLiteAssociationJoins(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	w, l, c := inv.Warehouses, inv.Placements, inv.Categories
	// The parent has NOCASE collation, while the child holds both ca and CA.
	stock := l.Join(l.Warehouse.Where(w.Region.Eq("CA")).Join("warehouse")).Order(l.Aisle.Asc())
	aisles, err := record.Pluck(ctx, db, l.Aisle.SelectFrom(stock))
	if err != nil || !slices.Equal(aisles, []string{"2", "4"}) {
		t.Fatal(aisles, err)
	}
	high := l.Aisle.Gt("3")
	empty := w.As("owner").Join(w.Placements.Where(high).Join("high").Left()).Where(arel.Ref[*inv.Warehouse]("high", arel.ColumnOf(l.Aisle)).IsNull())
	if rows, err := empty.All(ctx, db); err != nil || len(rows) != 2 || rows[0].Code != "B" || rows[1].Code != "B" {
		t.Fatal(rows, err)
	}
	tree := c.Join(c.Parent.Join("parent")).Join(c.Products.Join("items"))
	if rows, err := tree.All(ctx, db); err != nil || len(rows) != 2 || rows[0].ID != 2 || rows[1].ID != 2 {
		t.Fatal(rows, err)
	}
	if rows, err := c.Join(c.Parent.None().Join("parent").Left()).All(ctx, db); err != nil || len(rows) != 3 {
		t.Fatal(rows, err)
	}
	if len(db.binds) != 4 {
		t.Fatal(db.binds)
	}
}

func TestInverseOrderValidation(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p, c := inv.Products, inv.Categories
	span := arel.Range[*inv.Category, string, int64]{Column: "span", Subtype: "int8"}
	for _, order := range []arel.Order[*inv.Category]{{}, span.Lower().Asc()} {
		db.binds = nil
		owners := []inv.Category{{ID: 2}}
		err := record.Preload(ctx, db, owners, c.Products.Preload(p.Category.Order(order)))
		if err == nil || len(db.binds) != 1 || owners[0].Products != nil {
			t.Errorf("invalid inverse order returned %v, binds %v, products %d", err, db.binds, len(owners[0].Products))
		}
	}
}

func TestSQLiteRepeatedPreloadPath(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p, c := inv.Products, inv.Categories
	edge := c.Products.Preload(p.Placements)
	for depth := range 17 {
		db.binds = nil
		owners := []inv.Category{{ID: 2}, {ID: 2}}
		if err := record.Preload(ctx, db, owners, edge.Order(p.ID.Desc())); err != nil {
			t.Fatal(depth, err)
		}
		if !slices.Equal(db.binds, []int{1, 2}) {
			t.Fatalf("depth %d: expected only products and placements, got %v", depth, db.binds)
		}
		for i := range owners {
			products := owners[i].Products
			if len(products) != 2 || products[0].ID != 2 {
				t.Fatal("lost ordered products", depth, i)
			}
			for j := range products {
				item := &products[j]
				if item.Category != &owners[0] || len(item.Placements) != j+1 || item.Placements[0].Product != item {
					t.Fatal("missing nested path", depth, i, j)
				}
			}
		}
		edge = c.Products.Preload(p.Category.Preload(edge))
	}
	// A direct query might fetch only part of the association. Its
	// inverse still needs to load the entire requested collection.
	owner := inv.Category{ID: 2}
	again := p.Category.Preload(c.Products.Preload(p.Placements))
	one, err := c.Products.For(&owner).Where(p.ID.Eq(1)).Preload(again).All(ctx, db)
	if err != nil || len(one) != 1 || one[0].Category != &owner || len(owner.Products) != 2 || len(owner.Products[0].Placements) == 0 {
		t.Fatal("partial direct query", err)
	}
}

func TestSharedPreloadBranches(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	c, p, w := inv.Categories, inv.Products, inv.Warehouses
	products := c.Products.Order(p.ID.Asc())
	left := products.Preload(p.Placements)
	right := products.Preload(p.WarehousesThroughPlacements)
	base := record.RelationOf(c).Where(c.ID.Eq(2)).Preload(left)
	rows, err := base.Preload(right, products).All(ctx, db)
	if err != nil || len(rows) != 1 || len(rows[0].Products) != 2 {
		t.Fatal(rows, err)
	}
	if len(db.binds) != 4 {
		t.Errorf("category, products, placements, warehouses: %v", db.binds)
	}
	for i, product := range rows[0].Products {
		if len(product.Placements) != 2-i || len(product.WarehousesThroughPlacements) != 2-i || product.Category != &rows[0] {
			t.Fatal("lost product branch", i)
		}
	}
	original, err := base.First(ctx, db)
	if err != nil || original.Products[0].WarehousesThroughPlacements != nil {
		t.Fatal("changed original preload", err)
	}
	db.binds = nil
	items := []inv.Product{{ID: 1}}
	path := p.WarehousesThroughPlacements
	if err := record.Preload(ctx, db, items, path.Preload(w.Placements), path); err != nil {
		t.Fatal(err)
	}
	if len(db.binds) != 2 || len(items[0].WarehousesThroughPlacements) != 2 || items[0].WarehousesThroughPlacements[0].Placements == nil {
		t.Fatal("lost through branch", db.binds)
	}
}

func TestPreloadScopeOrder(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	c, p, w := inv.Categories, inv.Products, inv.Warehouses
	all := c.Products.Order(p.ID.Asc())
	for _, other := range []record.Preloader[inv.Category]{
		all.Where(p.ID.Eq(1)), all.None(), c.Products.Order(p.ID.Desc()),
	} {
		owners := []inv.Category{{ID: 2}}
		if err := record.Preload(ctx, db, owners, all, other, all.Preload(p.Placements)); err != nil {
			t.Fatal(err)
		}
		items := owners[0].Products
		if len(items) != 2 || items[0].ID != 1 || len(items[0].Placements) != 2 {
			t.Fatal("lost last scope", items)
		}
	}
	path := p.WarehousesThroughPlacements
	one := path.WhereThrough(inv.Placements.Aisle.Eq("4"))
	items := []inv.Product{{ID: 1}}
	if err := record.Preload(ctx, db, items, path, one.Preload(w.Placements)); err != nil {
		t.Fatal(err)
	}
	found := items[0].WarehousesThroughPlacements
	if len(found) != 1 || found[0].Code != "A" || len(found[0].Placements) != 2 {
		t.Fatal("lost middle filter", found)
	}
}

// Zero is a valid SQLite parent key. Check all nine transitions including
// editing a loaded pointer in place and clearing the relationship.
func TestParentEdits(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	if _, err := db.ExecContext(ctx, "INSERT INTO categories VALUES (0,NULL,'Root')"); err != nil {
		t.Fatal(err)
	}
	c := inv.Categories
	values := []sql.NullInt64{{}, {Valid: true}, {Int64: 1, Valid: true}}
	for _, from := range values {
		for _, to := range values {
			if _, err := db.ExecContext(ctx, "UPDATE categories SET parent_id=? WHERE id=2", from); err != nil {
				t.Fatal(err)
			}
			row, err := c.Find(ctx, db, 2)
			if err != nil {
				t.Fatal(err)
			}
			if !to.Valid {
				row.ParentID = nil
			} else if row.ParentID == nil {
				row.ParentID = &to.Int64
			} else {
				*row.ParentID = to.Int64
			}
			original, ok := c.Original(row)
			if !ok || (original.ParentID != nil) != from.Valid || from.Valid && *original.ParentID != from.Int64 {
				t.Fatalf("original for %v to %v: %v", from, to, original)
			}
			if _, tracked := c.Original(original); tracked {
				t.Fatal("tracked copy")
			}
			if original.ParentID != nil {
				*original.ParentID = 99
			}
			changes := c.Changes(row)
			if changes.Any() != (from != to) || changes.Changed(c.ParentID) != (from != to) {
				t.Fatalf("%v to %v: %v", from, to, changes.Names())
			}
			saved, err := c.Save(ctx, db, row)
			if err != nil || c.Changes(saved).Any() {
				t.Fatal(saved, err)
			}
			var got sql.NullInt64
			if err := db.QueryRowContext(ctx, "SELECT parent_id FROM categories WHERE id=2").Scan(&got); err != nil || got != to {
				t.Fatalf("%v to %v: got %v, %v", from, to, got, err)
			}
		}
	}
}

func TestFilteredCategoryPage(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	_, err := db.ExecContext(ctx, `
 INSERT INTO products(name, inventory_count, created_at, updated_at, category_id)
 VALUES ('Empty',0,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,2),
 ('Novel',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,3)`)
	if err != nil {
		t.Fatal(err)
	}
	c, p := inv.Categories, inv.Products
	stocked := c.Products.Where(p.InventoryCount.Gt(0))
	page := c.Join(stocked.Join("stocked")).Distinct().Order(c.ID.Asc()).Limit(2)
	for _, tc := range []struct {
		want []string
		load record.Association[inv.Category, inv.Product]
	}{
		{load: c.Products.Order(p.ID.Asc()), want: []string{"Green", "Black", "Empty"}},
		{load: stocked.Order(p.ID.Asc()), want: []string{"Green", "Black"}},
	} {
		db.binds = nil
		rows, err := record.RelationOf(page).Preload(tc.load).All(ctx, db)
		if err != nil || len(db.binds) != 2 || len(rows) != 2 || rows[0].Name != "Tea" || rows[1].Name != "Books" ||
			len(rows[1].Products) != 1 || rows[1].Products[0].Name != "Novel" {
			t.Fatal(rows, db.binds, err)
		}
		var got []string
		for _, item := range rows[0].Products {
			got = append(got, item.Name)
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("got %v, want %v", got, tc.want)
		}
	}
}

// A warehouse can stock multiple products in a category. A pick list
// needs every stop, while a delivery report wants each destination once.
func TestCategoryWarehouses(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	c, p, w := inv.Categories, inv.Products, inv.Warehouses
	path := p.WarehousesThroughPlacements
	products := c.Products.Order(p.ID.Asc()).Preload(path.Order(w.Region.Asc(), w.Code.Asc()))
	categories, err := record.RelationOf(c).Order(c.ID.Asc()).Preload(products).All(ctx, db)
	if err != nil || len(categories) != 3 || len(db.binds) != 3 {
		t.Fatal(categories, db.binds, err)
	}
	var stops []string
	for _, product := range categories[1].Products {
		for _, warehouse := range product.WarehousesThroughPlacements {
			stops = append(stops, warehouse.Region+"/"+warehouse.Code)
		}
	}
	if !slices.Equal(stops, []string{"CA/A", "US/B", "CA/A"}) {
		t.Fatal(stops)
	}

	// Distinct on the inner path alone would keep CA/A twice, once per product.
	type destination struct{ region, code string }
	region, code := arel.Ref[*inv.Product]("w", arel.ColumnOf(w.Region)), arel.Ref[*inv.Product]("w", arel.ColumnOf(w.Code))
	for _, category := range categories {
		q := c.Products.For(&category).Join(path.Join("w")).Distinct().Order(region.Asc(), code.Asc())
		got, err := record.Pluck(ctx, db, arel.SelectInto(q,
			arel.Into(region, func(d *destination) *string { return &d.region }),
			arel.Into(code, func(d *destination) *string { return &d.code })))
		var want []destination
		if category.Name == "Tea" {
			want = []destination{{"CA", "A"}, {"US", "B"}}
		}
		if err != nil || !slices.Equal(got, want) {
			t.Fatal(category.Name, got, err)
		}
	}
}
