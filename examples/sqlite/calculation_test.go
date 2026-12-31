package sqlite

import (
	"context"
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/sqlcore"
	"github.com/mbriggs/grail/record"
)

func TestInventoryCalculations(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	q := p.Order(p.ID.Desc()).Preload(p.Category)
	if n, err := q.Limit(0).Count(ctx, nil); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := q.Offset(1).Count(ctx, db); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if n, err := record.Pick(ctx, db, arel.CountOf(q.Limit(2), arel.NumberOf(p.CategoryID))); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := record.Pick(ctx, db, arel.CountOf(q.Distinct(), arel.NumberOf(p.CategoryID))); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	for _, page := range []record.Relation[inv.Product]{q.Limit(1), q.Offset(1)} {
		stock := arel.NumberOf(p.InventoryCount)
		_, sum := record.Pick(ctx, db, arel.Sum(page, stock))
		_, mean := record.Pick(ctx, db, arel.Average(page, stock))
		_, low := record.Pick(ctx, db, arel.Minimum(page, stock.Expr()))
		_, high := record.Pick(ctx, db, arel.Maximum(page, stock.Expr()))
		for _, err := range []error{sum, mean, low, high} {
			if err == nil || !strings.Contains(err.Error(), "use Derived") {
				t.Error(err)
			}
		}
	}
	if n, err := record.Pick(ctx, db, arel.Sum(arel.Derived(q.Limit(2), "page"), arel.NumberOf(p.CategoryID))); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if n, err := record.Pick(ctx, db, arel.Sum(q.Distinct(), arel.NumberOf(p.CategoryID))); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if n, err := record.Pick(ctx, db, arel.Average(q, arel.NumberOf(p.InventoryCount))); err != nil || n == nil || *n != 3 {
		t.Fatal(n, err)
	}
	if n, err := record.Pick(ctx, db, arel.Minimum(q, arel.ColumnOf(p.Name).Expr())); err != nil || n == nil || *n != "Black" {
		t.Fatal(n, err)
	}
	if n, err := record.Pick(ctx, db, arel.Maximum(q, arel.NumberOf(p.InventoryCount).Expr())); err != nil || n == nil || *n != 5 {
		t.Fatal(n, err)
	}
	for _, s := range []record.Relation[inv.Product]{q.Where(p.ID.In()), q.Limit(0), q.Where(p.Name.Glob("M*"))} {
		if n, err := record.Pick(ctx, db, arel.Sum(s, arel.NumberOf(p.CategoryID))); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		if n, err := record.Pick(ctx, db, arel.Average(s, arel.NumberOf(p.CategoryID))); err != nil || n != nil {
			t.Fatal(n, err)
		}
	}
	type group struct {
		Category *int64
		Average  *float64
		Stock    int64
	}
	groups, err := record.Pluck(ctx, db, arel.SelectInto(record.RelationOf(p).Query().GroupBy(arel.NumberOf(p.CategoryID)).Order(p.CategoryID.Asc()),
		arel.IntoNull(arel.NumberOf(p.CategoryID), func(g *group) **int64 { return &g.Category }),
		arel.Into(arel.NumberOf(p.InventoryCount).SumDistinct(), func(g *group) *int64 { return &g.Stock }),
		arel.IntoNull(arel.NumberOf(p.InventoryCount).AvgDistinct(), func(g *group) **float64 { return &g.Average })))
	if err != nil || len(groups) != 2 || groups[0].Category != nil || groups[1].Stock != 9 || *groups[1].Average != 4.5 {
		t.Fatal(groups, err)
	}
	// HAVING evaluates the whole three-row input. A surviving aggregate
	// contributes its non-NULL count only if the page includes row zero.
	for _, tc := range []struct {
		minimum, limit, offset int
		groups, all, unique    int64
	}{
		{3, 1, 0, 1, 2, 1},
		{3, 5, 0, 1, 2, 1},
		{4, 1, 0, 0, 0, 0},
		{3, 0, 0, 0, 0, 0},
		{3, 1, 1, 0, 0, 0},
	} {
		page := q.Having(arel.Count[*inv.Product]().Gte(int64(tc.minimum))).Limit(tc.limit).Offset(tc.offset)
		n, err := page.Count(ctx, db)
		if err != nil || n != tc.groups {
			t.Fatal(tc, n, err)
		}
		all, err := record.Pick(ctx, db, arel.CountOf(page, arel.NumberOf(p.CategoryID)))
		if err != nil || all != tc.all {
			t.Fatal(tc, all, err)
		}
		unique, err := record.Pick(ctx, db, arel.CountOf(page.Distinct(), arel.NumberOf(p.CategoryID)))
		if err != nil || unique != tc.unique {
			t.Fatal(tc, unique, err)
		}
	}
}

func TestInventoryTimeCalculations(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	row, err := p.Where(p.ID.Eq(3)).First(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	stamp, err := record.Pick(ctx, db, arel.Maximum(p, arel.ColumnOf(p.CreatedAt).Expr()))
	if err != nil || stamp == nil || !stamp.Equal(row.CreatedAt) {
		t.Fatal(stamp, err)
	}
	dates, err := record.Pluck(ctx, db, arel.ColumnOf(p.CreatedAt).Expr().Min().SelectFrom(record.RelationOf(p)))
	if err != nil || len(dates) != 1 || !dates[0].Equal(row.CreatedAt) {
		t.Fatal(dates, err)
	}
	if v, err := record.Pick(ctx, db, arel.Minimum(p.Where(p.ID.In()), arel.ColumnOf(p.CreatedAt).Expr())); err != nil || v != nil {
		t.Fatal(v, err)
	}
}

func TestInventoryCardinality(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	q := p.Order(p.ID.Desc()).Preload(p.Category)
	for _, tc := range []struct {
		page  record.Relation[inv.Product]
		count int
	}{
		{q, 3}, {q.Limit(0), 0}, {q.Offset(1), 2}, {q.Offset(2), 1}, {q.Offset(3), 0}, {q.Offset(1).Limit(1), 1}, {q.Limit(8), 3},
	} {
		var conn record.DB = db
		if sqlcore.LimitZero(tc.page.Query()) {
			conn = nil
		}
		for _, check := range []struct {
			f    func(context.Context, record.DB) (bool, error)
			want bool
		}{
			{tc.page.Exists, tc.count > 0}, {tc.page.One, tc.count == 1}, {tc.page.Many, tc.count > 1},
		} {
			if got, err := check.f(ctx, conn); err != nil || got != check.want {
				t.Fatalf("page of %d: got %v, want %v, error %v", tc.count, got, check.want, err)
			}
		}
	}
	empty := q.Where(p.ID.Eq(-1)).Having(arel.Count[*inv.Product]().Eq(0))
	if one, err := empty.One(ctx, db); err != nil || !one {
		t.Fatal("expected one group over empty input", one, err)
	}
	for _, scope := range []record.Relation[inv.Product]{empty, empty.None()} {
		exists, err := scope.Exists(ctx, db)
		if err != nil || exists == sqlcore.IsNone(scope.Query()) {
			t.Fatal("whole input", exists, err)
		}
		n, err := p.Where(arel.Exists[*inv.Product](scope)).Count(ctx, db)
		if err != nil || exists && n != 3 || !exists && n != 0 {
			t.Fatal("nested", exists, n, err)
		}
	}
	byCategory := p.GroupBy(arel.NumberOf(p.CategoryID))
	if n, err := byCategory.Count(ctx, db); err != nil || n != 2 {
		t.Fatal("including NULL category", n, err)
	}
	if one, err := byCategory.Having(arel.Count[*inv.Product]().Gt(1)).One(ctx, db); err != nil || !one {
		t.Fatal("repeated category", one, err)
	}
	// Three groups of one product, but only one distinct group size.
	byName := p.GroupBy(arel.ColumnOf(p.Name)).Distinct()
	sizes := byName.Query().Project(arel.Count[*inv.Product]())
	if n, err := record.Pick(ctx, db, sqlcore.LimitedCount(sizes, 4)); err != nil || n != 1 {
		t.Fatal("distinct group sizes", n, err)
	}
	if n, err := byName.Count(ctx, db); err != nil || n != 3 {
		t.Fatal("distinct names", n, err)
	}
	distinct := record.RelationOf(p).Query().Project(arel.NumberOf(p.CategoryID)).Distinct().Offset(1)
	if n, err := record.Pick(ctx, db, sqlcore.LimitedCount(distinct, 2)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
