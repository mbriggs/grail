package sqlite

import (
	"slices"
	"testing"

	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/record"
)

func TestNumberedPages(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	matching, err := p.Count(ctx, db)
	if err != nil || matching != 3 {
		t.Fatal(matching, err)
	}
	for number, want := range map[int64][]int64{0: {1, 2}, 1: {1, 2}, 2: {3}, 9: {3}} {
		page := record.PageOf(number, 2, matching)
		rows, err := p.Order(p.ID.Asc()).Limit(2).Offset(int(page.Offset)).All(ctx, db)
		if err != nil || page.Pages != 2 {
			t.Fatal(page, err)
		}
		var ids []int64
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		if !slices.Equal(ids, want) {
			t.Errorf("page %d: %v, want %v", number, ids, want)
		}
	}
}
