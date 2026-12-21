package main

import (
	"math"
	"testing"

	"github.com/mbriggs/grail/arel"
	inv "github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestStockCalculations(t *testing.T) {
	t.Parallel()
	ctx, records := t.Context(), pg.Wrap(storeDB(t))
	p := inv.Products
	var ids int64
	for _, count := range []int32{math.MaxInt32, math.MaxInt32, 2} {
		product, err := inv.Products.Create(ctx, records, p.Name.Set("Tea"), p.InventoryCount.Set(count))
		check(t, err)
		ids += product.ID
	}
	q := record.RelationOf(p.Collection).Where(p.Name.Eq("Tea")).Order(p.ID.Desc())
	total, err := record.Pick(ctx, records, arel.Sum(q, arel.NumberOf(p.InventoryCount)))
	check(t, err)
	if total != 1<<32 {
		t.Fatal(total)
	}
	mean, err := record.Pick(ctx, records, arel.Average(q.Distinct(), arel.NumberOf(p.InventoryCount)))
	check(t, err)
	if mean == nil {
		t.Fatal("missing average")
	}
	f, err := mean.Float64Value()
	check(t, err)
	if !f.Valid || f.Float64 != 1073741824.5 {
		t.Fatal(f)
	}
	for _, tc := range []struct {
		src  arel.Scope[*inv.Product]
		want int64
	}{{q, ids}, {q.Where(p.ID.In()), 0}, {q.Offset(1), 0}} {
		n, pickErr := record.Pick(ctx, records, arel.Sum(tc.src, arel.NumberOf(p.ID)))
		check(t, pickErr)
		v, pickErr := n.Int64Value()
		check(t, pickErr)
		if !v.Valid || v.Int64 != tc.want {
			t.Fatal(v, tc.want)
		}
	}
	low, err := record.Pick(ctx, records, arel.Minimum(arel.Derived(q.Limit(1), "latest"), arel.NumberOf(p.InventoryCount)))
	check(t, err)
	if low == nil || *low != 2 {
		t.Fatal(low)
	}
	levels := q.GroupBy(arel.ColumnOf(p.InventoryCount))
	for _, scope := range []record.Relation[inv.Product]{levels, levels.Distinct()} {
		n, err := scope.Count(ctx, records)
		check(t, err)
		if n != 2 {
			t.Fatal("stock levels", n)
		}
		one, err := scope.Having(arel.Count[*inv.Product]().Gt(1)).One(ctx, records)
		check(t, err)
		if !one {
			t.Fatal("expected one repeated stock level")
		}
	}
	empty := record.RelationOf(p.Collection).Where(p.ID.Eq(-1)).Having(arel.Count[*inv.Product]().Eq(0))
	for i, scope := range []record.Relation[inv.Product]{empty, empty.None()} {
		n, err := q.Where(arel.Exists[*inv.Product](scope)).Count(ctx, records)
		check(t, err)
		if n != []int64{3, 0}[i] {
			t.Fatal("nested existence", i, n)
		}
	}
	// The first page contains one aggregate over all three products.
	qualified := q.Having(arel.Count[*inv.Product]().Eq(3)).Distinct()
	for offset, want := range []int64{2, 0} {
		page := qualified.Limit(1).Offset(offset)
		groups, err := page.Count(ctx, records)
		check(t, err)
		exists, err := page.Exists(ctx, records)
		check(t, err)
		if groups != int64(1-offset) || exists != (offset == 0) {
			t.Fatal(offset, groups, exists)
		}
		n, err := record.Pick(ctx, records, arel.CountOf(page, arel.NumberOf(p.InventoryCount)))
		check(t, err)
		if n != want {
			t.Fatal(offset, n, want)
		}
	}
}
