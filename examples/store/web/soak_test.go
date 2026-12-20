//go:build soak

package web

import (
	"fmt"
	"os"
	"testing"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
)

func TestSoak(t *testing.T) {
	db := testdb.Postgres(t, os.DirFS("../db/migrate"))
	product, err := inventory.Products.Create(t.Context(), db, inventory.Products.Name.Set("Tea"), inventory.Products.InventoryCount.Set(1))
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/products/%d", product.ID)
	testcases.Soak(t, Routes(db), []string{"/products", path, path + "/edit"}, nil)
}
