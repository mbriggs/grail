package main

import (
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/examples/store/web"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/web/webtest"
)

func TestStockCount(t *testing.T) {
	pool := testdb.Postgres(t, os.DirFS("db/migrate"))
	db := pg.Wrap(pool)
	for i, name := range []string{"Mug", "Tea", "Tray"} {
		_, err := inventory.Products.Create(t.Context(), db, inventory.Products.Name.Set(name), inventory.Products.InventoryCount.Set(int32(i+1)))
		check(t, err)
	}
	stock := func(want string) {
		t.Helper()
		var got string
		check(t, pool.QueryRow(t.Context(), "SELECT string_agg(name || inventory_count, ' ' ORDER BY id) FROM products").Scan(&got))
		if got != want {
			t.Fatalf("stock is %s, want %s", got, want)
		}
	}
	staff := webtest.New(t, web.Routes(db), "http://store.test")
	const editor, action = "/stock-count/edit", "/stock-count"
	page := staff.Get(editor, 200)

	// One bad count saves nothing and keeps both entries.
	bad := staff.SubmitFrom(page, action, url.Values{"products[0][units]": {"10"}, "products[1][units]": {"2x"}}, 422)
	webtest.AssertText(t, bad, "Enter a whole number.")
	for _, typed := range []string{`value="10"`, `value="2x"`} {
		if !strings.Contains(bad.Body.String(), typed) {
			t.Error("lost", typed)
		}
	}
	webtest.AssertText(t, staff.SubmitFrom(page, action, url.Values{"products[2][units]": {"-1"}}, 422), "Stock cannot be negative.")
	stock("Mug1 Tea2 Tray3")

	// Someone sells a mug and a tray. Only the mug was counted, so only its row asks again.
	_, err := pool.Exec(t.Context(), "UPDATE products SET inventory_count=inventory_count-1, lock_version=lock_version+1 WHERE name IN ('Mug', 'Tray')")
	check(t, err)
	stale := staff.SubmitFrom(page, action, url.Values{"products[0][units]": {"10"}, "products[1][units]": {"20"}}, 422)
	webtest.AssertText(t, stale, "Stock is now 0. Check your count and save again.")
	if strings.Contains(stale.Body.String(), "now 2") {
		t.Error("asked about a row that nobody counted")
	}
	stock("Mug0 Tea2 Tray2")
	webtest.AssertRedirect(t, staff.SubmitFrom(stale, action, nil, 303), "/products")
	stock("Mug10 Tea20 Tray2")

	// A deleted product keeps what was typed for the rest.
	page = staff.Get(editor, 200)
	_, err = pool.Exec(t.Context(), "DELETE FROM products WHERE name='Mug'")
	check(t, err)
	gone := staff.SubmitFrom(page, action, url.Values{"products[1][units]": {"25"}}, 422)
	webtest.AssertText(t, gone, "A product was deleted. Check the rest and save again.")
	webtest.AssertRedirect(t, staff.SubmitFrom(gone, action, nil, 303), "/products")
	stock("Tea25 Tray2")

	// A row without an ID can't add a product.
	forged := staff.FormValues(staff.Get(editor, 200), action, nil)
	forged.Set("products[9][units]", "5")
	staff.Post(action, forged, 400)
	stock("Tea25 Tray2")
}
