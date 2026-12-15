package sqlite

import (
	"context"
	"testing"

	"github.com/mbriggs/grail/arel"
	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	orm "github.com/mbriggs/grail/record/sqlite"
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
	if n, err := orm.Pick(ctx, db, arel.CountOf(q.Limit(2), p.CategoryID)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := orm.Pick(ctx, db, arel.CountOf(q.Distinct(), p.CategoryID)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := orm.Pick(ctx, db, arel.Sum(q.Limit(1), p.InventoryCount)); err != nil || n != 9 {
		t.Fatal(n, err)
	}
	if n, err := orm.Pick(ctx, db, arel.Sum(q.Offset(1), p.InventoryCount)); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := orm.Pick(ctx, db, arel.Sum(q.Distinct(), p.CategoryID)); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if n, err := orm.Pick(ctx, db, arel.Average(q, p.InventoryCount)); err != nil || n == nil || *n != 3 {
		t.Fatal(n, err)
	}
	if n, err := orm.Pick(ctx, db, arel.Minimum(q, p.Name)); err != nil || n == nil || *n != "Black" {
		t.Fatal(n, err)
	}
	if n, err := orm.Pick(ctx, db, arel.Maximum(q, p.InventoryCount)); err != nil || n == nil || *n != 5 {
		t.Fatal(n, err)
	}
	for _, s := range []orm.Relation[inv.Product]{q.Where(p.ID.In()), q.Limit(0), q.Where(p.Name.Glob("M*"))} {
		if n, err := orm.Pick(ctx, db, arel.Sum(s, p.CategoryID)); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		if n, err := orm.Pick(ctx, db, arel.Average(s, p.CategoryID)); err != nil || n != nil {
			t.Fatal(n, err)
		}
	}
	type group struct {
		Category *int64
		Stock    int64
		Average  *float64
	}
	groups, err := orm.Pluck(ctx, db, arel.SelectInto(p.Query().GroupBy(p.CategoryID).Order(p.CategoryID.Asc()),
		arel.IntoNull(p.CategoryID, func(g *group) **int64 { return &g.Category }),
		arel.Into(p.InventoryCount.SumDistinct(), func(g *group) *int64 { return &g.Stock }),
		arel.IntoNull(p.InventoryCount.AvgDistinct(), func(g *group) **float64 { return &g.Average })))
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
		all, err := orm.Pick(ctx, db, arel.CountOf(page, p.CategoryID))
		if err != nil || all != tc.all {
			t.Fatal(tc, all, err)
		}
		unique, err := orm.Pick(ctx, db, arel.CountOf(page.Distinct(), p.CategoryID))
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
	stamp, err := orm.Pick(ctx, db, arel.Maximum(p, p.CreatedAt))
	if err != nil || stamp == nil || !stamp.Equal(row.CreatedAt) {
		t.Fatal(stamp, err)
	}
	dates, err := orm.Pluck(ctx, db, p.CreatedAt.Min().SelectFrom(p))
	if err != nil || len(dates) != 1 || !dates[0].Equal(row.CreatedAt) {
		t.Fatal(dates, err)
	}
	if v, err := orm.Pick(ctx, db, arel.Minimum(p.Where(p.ID.In()), p.CreatedAt)); err != nil || v != nil {
		t.Fatal(v, err)
	}
}

func TestInventoryCardinality(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	q := p.Order(p.ID.Desc()).Preload(p.Category)
	for _, tc := range []struct {
		page  orm.Relation[inv.Product]
		count int
	}{
		{q, 3}, {q.Limit(0), 0}, {q.Offset(1), 2}, {q.Offset(2), 1}, {q.Offset(3), 0}, {q.Offset(1).Limit(1), 1}, {q.Limit(8), 3},
	} {
		var conn orm.DB = db
		if tc.page.Query().LimitZero() {
			conn = nil
		}
		for _, check := range []struct {
			f    func(context.Context, orm.DB) (bool, error)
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
	for _, scope := range []orm.Relation[inv.Product]{empty, empty.None()} {
		exists, err := scope.Exists(ctx, db)
		if err != nil || exists == scope.Query().IsNone() {
			t.Fatal("whole input", exists, err)
		}
		n, err := p.Where(arel.Exists[*inv.Product](scope)).Count(ctx, db)
		if err != nil || exists && n != 3 || !exists && n != 0 {
			t.Fatal("nested", exists, n, err)
		}
	}
	byCategory := p.GroupBy(p.CategoryID)
	if n, err := byCategory.Count(ctx, db); err != nil || n != 2 {
		t.Fatal("including NULL category", n, err)
	}
	if one, err := byCategory.Having(arel.Count[*inv.Product]().Gt(1)).One(ctx, db); err != nil || !one {
		t.Fatal("repeated category", one, err)
	}
	// Three groups of one product, but only one distinct group size.
	byName := p.GroupBy(p.Name).Distinct()
	sizes := byName.Query().Project(arel.Count[*inv.Product]())
	if n, err := orm.Pick(ctx, db, arel.LimitedCount(sizes, 4)); err != nil || n != 1 {
		t.Fatal("distinct group sizes", n, err)
	}
	if n, err := byName.Count(ctx, db); err != nil || n != 3 {
		t.Fatal("distinct names", n, err)
	}
	distinct := p.Query().Project(p.CategoryID).Distinct().Offset(1)
	if n, err := orm.Pick(ctx, db, arel.LimitedCount(distinct, 2)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
