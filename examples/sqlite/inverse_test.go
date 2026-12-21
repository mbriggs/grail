package sqlite

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestRailsInverseTraversal(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	pg := testdb.Postgres(t)
	cmd := testcases.Ruby(t.Context(), "-I"+root+"/activemodel/lib", "-I"+root+"/activerecord/lib", "-I"+root+"/activesupport/lib", "testdata/inverse.rb")
	cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+pg.Config().ConnString())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	var want [][]int64
	if err := json.Unmarshal(out, &want); err != nil {
		t.Fatal(err, string(out))
	}
	if got := inverseTraversal(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("queries and IDs %v, Rails %v", got, want)
	}
}

func inverseTraversal(t *testing.T) [][]int64 {
	t.Helper()
	ctx, db := catalog(t)
	c, p := inv.Categories, inv.Products
	var result [][]int64
	options := []record.Association[inv.Category, inv.Product]{c.Products.Where(p.ID.Eq(1)), c.Products.Order(p.ID.Desc())}
	for i := range options {
		outer := &options[i]
		owners := []inv.Category{{ID: 2}, {ID: 2}}
		want, err := outer.For(&owners[0]).All(ctx, sqlite.Wrap(db.DB))
		if err != nil || len(want) == 0 {
			t.Fatal(want, err)
		}
		for _, inner := range []record.Preloader[inv.Category]{outer, c.Products} {
			db.binds = nil
			if err := record.Preload(ctx, db, owners, outer.Preload(p.Category.Preload(inner))); err != nil {
				t.Fatal(err)
			}
			if len(db.binds) != 1 || len(owners[0].Products) != len(want) || len(owners[1].Products) != len(want) {
				t.Fatalf("binds %v, want %d products per owner", db.binds, len(want))
			}
			for i, row := range want {
				got := &owners[0].Products[i]
				if got.ID != row.ID || got.Category != &owners[0] || got != &owners[1].Products[i] {
					t.Fatalf("lost inverse at product %d", row.ID)
				}
			}
		}
		trace := []int64{int64(len(db.binds))}
		for _, row := range owners[0].Products {
			trace = append(trace, row.ID)
		}
		result = append(result, trace)
	}
	return result
}

func TestInverseTraversal(t *testing.T) {
	t.Parallel()
	t.Run("reuse", func(t *testing.T) { inverseTraversal(t) })
	ctx, db := catalog(t)
	c, p := inv.Categories, inv.Products
	outer := c.Products.Order(p.ID.Desc())
	for _, inner := range []record.Preloader[inv.Category]{c.Products.Where(p.ID.Eq(1)), c.Products.None(), c.Products.Order(p.ID.Asc())} {
		db.binds = nil
		owners := []inv.Category{{ID: 2, Products: []inv.Product{{ID: 99}}}}
		err := record.Preload(ctx, db, owners, outer.Preload(p.Category.Preload(inner)))
		if err == nil || !strings.Contains(err.Error(), "Category.Products") || len(db.binds) != 1 || len(owners[0].Products) != 1 || owners[0].Products[0].ID != 99 {
			t.Errorf("conflicting inner scope: %v, binds %v, products %v", err, db.binds, owners[0].Products)
		}
	}
}
