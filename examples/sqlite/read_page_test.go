package sqlite

import (
	"math"
	"slices"
	"testing"

	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

func TestReadPage(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t) // It has three products.
	p := inv.Products
	for _, tt := range []struct {
		number int64
		size   int
		want   []int64
		more   bool
	}{
		{1, 2, []int64{3, 2}, true}, {2, 2, []int64{1}, false}, {1, 3, []int64{3, 2, 1}, false}, {3, 1, []int64{1}, false},
		{0, 2, []int64{3, 2}, true}, {math.MinInt64, 2, []int64{3, 2}, true},
		{3, 2, nil, false}, {math.MaxInt64, 50, nil, false}, {20_002, 50, nil, false}, {1_000_001, 1, nil, false}, {math.MaxInt64, 1, nil, false},
	} {
		page, err := p.Order(p.ID.Desc()).Preload(p.Category).ReadPage(ctx, db, tt.number, tt.size)
		if err != nil {
			t.Fatal(tt, err)
		}
		var ids []int64
		for _, row := range page.Rows {
			ids = append(ids, row.ID)
			if row.CategoryID != nil && row.Category == nil {
				t.Errorf("%v: the page lost its preload", tt)
			}
		}
		if !slices.Equal(ids, tt.want) || page.More != tt.more || page.Number != max(tt.number, 1) {
			t.Errorf("page %d of %d: %v %v", tt.number, tt.size, ids, page.More)
		}
	}
	// Only the row after this page has a category, so nothing needs loading.
	pool, take := testdb.SQLiteQueries(t, db.pool)
	page, err := p.Order(p.ID.Desc()).Preload(p.Category).ReadPage(ctx, sqlite.Wrap(pool), 1, 1)
	if err != nil || !page.More || len(page.Rows) != 1 || page.Rows[0].CategoryID != nil || take() != 1 {
		t.Error("loaded records for the row after the page", page, err)
	}
	// A limit of the query's own covers all its pages.
	two := p.Order(p.ID.Desc()).Limit(2)
	first, err := two.ReadPage(ctx, db, 1, 1)
	second, err2 := two.ReadPage(ctx, db, 2, 1)
	if err != nil || err2 != nil || !first.More || second.More || len(second.Rows) != 1 || second.Rows[0].ID != 2 {
		t.Error("read past the query's limit", first, second, err, err2)
	}
	if none, err := p.Limit(0).ReadPage(ctx, db, 1, 2); err != nil || len(none.Rows) != 0 || none.More {
		t.Error("read past a limit of 0", none, err)
	}
	for _, size := range []int{0, -1, math.MaxInt} {
		if _, err := p.ReadPage(ctx, db, 1, size); err == nil {
			t.Error("accepted a page of", size)
		}
	}
}
