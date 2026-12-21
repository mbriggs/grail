package main

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/mbriggs/grail/arel"
	inv "github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/sqlcore"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestEmptyStockScope(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	p := inv.Products
	q := record.RelationOf(p.Collection).None().Where(p.InventoryCount.Eq(0)).Preload(p.Subscribers)
	if _, err := q.FindMany(ctx, nil, inv.Products.Key(1)); !errtree.Exact(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if ok, err := q.Limit(1).Contains(ctx, nil, inv.Product{ID: 1}); err != nil || ok {
		t.Fatal(ok, err)
	}
	if err := q.FindEach(ctx, nil, record.BatchOptions[inv.Product]{}, func(*inv.Product) error { t.Fatal("unexpected product"); return nil }); err != nil {
		t.Fatal(err)
	}
	if rows, err := inv.Products.TouchWhere(ctx, nil, q); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if rows, err := inv.Products.UpdateCountersWhere(ctx, nil, q, record.Add(p.InventoryCount, 1)); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

func TestEmptySubscriberPreload(t *testing.T) {
	ctx := t.Context()
	p := inv.Products
	owners := []inv.Product{{ID: 1, Subscribers: []inv.Subscriber{{ID: 7}}}}
	invalid := errors.New("invalid subscriber filter")
	path := p.Subscribers.Where(sqlcore.InvalidPredicate[*inv.Subscriber](invalid)).None()
	if err := record.Preload(ctx, nil, owners, path); !errors.Is(err, invalid) {
		t.Errorf("lost preload error: %v", err)
	}
	if len(owners[0].Subscribers) != 1 || owners[0].Subscribers[0].ID != 7 {
		t.Fatal("invalid preload cleared subscribers")
	}
	if err := record.Preload(ctx, nil, owners, p.Subscribers.None()); err != nil {
		t.Fatal(err)
	}
	if owners[0].Subscribers == nil || len(owners[0].Subscribers) != 0 {
		t.Fatal("valid empty preload left stale data")
	}
}

func TestSubscriberInverseScopeOrder(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	records := pg.Wrap(db)
	p, s := inv.Products, inv.Subscribers
	product, err := p.Create(ctx, records, p.Name.Set("Tea"), p.InventoryCount.Set(1))
	check(t, err)
	_, err = s.Create(ctx, records, s.ProductID.Set(product.ID), s.Email.Set("reader@example.org"))
	check(t, err)
	probe := &finderProbe{DB: db}
	// Repeated inverse paths must resolve against the original collection.
	for _, tc := range []struct {
		path    record.Preloader[inv.Subscriber]
		name    string
		restore bool
	}{
		{name: "restore", path: s.Product.Preload(p.Subscribers.Preload(s.Product.None(), s.Product)), restore: true},
		{name: "clear", path: s.Product.Preload(p.Subscribers.Preload(s.Product, s.Product.None())), restore: false},
	} {
		probe.calls = 0
		owner, err := record.RelationOf(p.Collection).Preload(p.Subscribers.Preload(tc.path)).First(ctx, pg.Wrap(probe))
		check(t, err)
		if probe.calls != 2 || len(owner.Subscribers) != 1 {
			t.Fatal(tc.name, probe.calls, owner)
		}
		var want *inv.Product
		if tc.restore {
			want = owner
		}
		if got := owner.Subscribers[0].Product; got != want {
			t.Fatalf("%s got %p, want %p", tc.name, got, want)
		}
	}
}

func TestZeroStockPage(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	p := inv.Products
	q := record.RelationOf(p.Collection).Order(p.ID.Desc()).Preload(p.Subscribers).Limit(0)
	if rows, err := q.All(ctx, nil); err != nil || rows == nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if _, err := q.Last(ctx, nil); !errtree.Exact(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := q.Limit(1).Nth(ctx, nil, 1); !errtree.Exact(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := record.Pick(ctx, nil, p.Name.SelectFrom(q)); !errtree.Exact(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	for _, projection := range []arel.Projection[int64]{
		sqlcore.LimitedCount(p, 0), arel.CountOf(q, arel.ColumnOf(p.Name)), arel.Sum(q, arel.NumberOf(p.InventoryCount)),
	} {
		rows, err := record.Pluck(ctx, nil, projection)
		if err != nil || len(rows) != 1 || rows[0] != 0 {
			t.Fatal(rows, err)
		}
	}
	total, err := record.Pick(ctx, nil, arel.Sum(q, arel.NumberOf(p.ID)))
	check(t, err)
	if !total.Valid || total.Int.Sign() != 0 {
		t.Fatal(total)
	}
	if mean, err := record.Pick(ctx, nil, arel.Average(q, arel.NumberOf(p.ID))); err != nil || mean != nil {
		t.Fatal(mean, err)
	}
	if _, err := record.Pick(ctx, nil, arel.Sum(q.Offset(-1), arel.NumberOf(p.InventoryCount))); err == nil {
		t.Fatal("accepted negative offset")
	}
}

// PostgreSQL fires statement triggers even when the predicate matches no
// rows. Only the positive page below should reach the database.
func TestEmptyWriteTriggers(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	records := pg.Wrap(db)
	_, err := db.Exec(ctx, `
		CREATE TEMP TABLE audit(op text);
		CREATE FUNCTION audit_stock() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN INSERT INTO pg_temp.audit VALUES (TG_OP); RETURN NULL; END $$;
		CREATE TRIGGER audit_stock AFTER UPDATE OR DELETE ON products
		FOR EACH STATEMENT EXECUTE FUNCTION audit_stock()`)
	check(t, err)
	p := inv.Products
	scope := record.RelationOf(p.Collection).Where(p.ID.Eq(-1)).GroupBy(arel.ColumnOf(p.ID))
	for _, page := range []record.Relation[inv.Product]{scope.None(), scope.Limit(0), scope.Limit(1)} {
		_, err = page.UpdateAll(ctx, records, p.InventoryCount.Set(1))
		check(t, err)
		_, err = p.UpdateCountersWhere(ctx, records, page, record.Add(p.InventoryCount, 1))
		check(t, err)
		_, err = p.TouchWhere(ctx, records, page)
		check(t, err)
		_, err = page.DeleteAll(ctx, records)
		check(t, err)
		var n int
		check(t, db.QueryRow(ctx, "SELECT count(*) FROM audit").Scan(&n))
		want := 0
		if !sqlcore.IsNone(page.Query()) && !sqlcore.LimitZero(page.Query()) {
			want = 4
		}
		if n != want {
			t.Fatalf("trigger calls = %d, want %d", n, want)
		}
	}
}
