package web_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"example.com/shop/domain"
	"example.com/shop/domain/item"
	"example.com/shop/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestStockEditor(t *testing.T) {
	ctx := t.Context()
	db := requestDB(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	handler, err := web.Routes(db)
	check(err)
	client := webtest.New(t, handler, "https://shop.example")
	signInForTest(t, db, client)
	category := func(name string) string {
		row, err := domain.Categories.Create(ctx, db, domain.Categories.Name.Set(name))
		check(err)
		return strconv.FormatInt(row.ID, 10)
	}
	kitchen := category("Kitchen")
	page := client.Get("/items/new", 200)
	token := webtest.Token(t, page)
	values := url.Values{"authenticity_token": {token}, "item[name]": {"Mug"}, "item[quantity]": {"5"}, "item[category_id]": {kitchen}}
	values["item[notify]"] = []string{"0", "1"} // Create ignores the edit form's choice.
	path := client.Post("/items", values, 303).Header().Get("Location")
	values.Del("item[notify]")
	webtest.AssertValue(t, client.Get(path+"/edit", 200), "item[category_id]", kitchen)
	shelf := category("Shelf & table")
	values.Set("_method", "PATCH")
	values.Set("version", "0")
	values.Set("item[category_id]", shelf)
	values.Set("item[name]", "Cup")
	values.Set("item[quantity]", "bad")
	values["item[notify]"] = []string{"0", "1"}
	notices := func(want int64) {
		t.Helper()
		stats, err := item.Notices.Stats(ctx, db)
		check(err)
		if int64(stats.Ready) != want {
			t.Fatalf("%d notices, want %d", stats.Ready, want)
		}
	}
	webtest.AssertChecked(t, client.Get(path+"/edit", 200), "item[notify]", false)
	rejected := client.Post(path, values, 422)
	webtest.AssertChecked(t, rejected, "item[notify]", true)
	webtest.AssertControlValue(t, rejected, "version", "0")
	notices(0)
	webtest.AssertText(t, rejected, "Editing Mug")
	webtest.AssertValue(t, rejected, "item[name]", "Cup")
	webtest.AssertValue(t, rejected, "item[category_id]", shelf)
	webtest.AssertText(t, rejected, "Shelf & table")
	webtest.AssertValue(t, rejected, "item[quantity]", "bad")
	values.Set("item[name]", "Mug")
	values.Set("item[quantity]", "7")
	client.Post(path, values, 303)
	notices(1)
	webtest.AssertChecked(t, client.Get(path+"/edit", 200), "item[notify]", false)
	category("New choice")
	values.Set("item[category_id]", kitchen)
	values.Set("item[name]", "Glass")
	stale := client.Post(path, values, 409)
	webtest.AssertText(t, stale, "Editing Mug")
	webtest.AssertControlValue(t, stale, "item[name]", "Glass")
	webtest.AssertControlValue(t, stale, "item[category_id]", kitchen)
	webtest.AssertChecked(t, stale, "item[notify]", true)
	notices(1)
	webtest.AssertText(t, stale, "New choice")
	row, err := domain.Items.Where(domain.Items.Name.Eq("Mug")).First(ctx, db)
	check(err)
	if row.Quantity != 7 || strconv.FormatInt(row.CategoryID, 10) != shelf {
		t.Fatal(row)
	}
	restock := path + "/restock"
	form := url.Values{"authenticity_token": {token}}
	if strings.Contains(client.Get(path, 200).Body.String(), restock) {
		t.Fatal("customer sees restock button")
	}
	client.Post(restock, form, 403)
	_, err = domain.Users.Where(domain.Users.EmailAddress.Eq("customer@example.org")).UpdateAll(ctx, db, domain.Users.Staff.Set(1))
	check(err)
	staff := client.Get(path, 200)
	if !strings.Contains(staff.Body.String(), `action="`+restock+`"`) {
		t.Fatal("missing staff restock form", staff.Body)
	}
	form.Set("authenticity_token", webtest.Token(t, staff))
	for range 5 {
		webtest.AssertRedirect(t, client.Post(restock, form, 303), path)
	}
	req := webtest.Form(t, http.MethodPost, restock, form)
	req.Header.Set("Turbo-Frame", "stock")
	panel := client.Do(req, 200).Body.String()
	if !strings.Contains(panel, restock) || strings.Contains(panel, "<!doctype") || !strings.Contains(panel, `<turbo-frame id="stock">`) {
		t.Fatal(panel)
	}
	deliveries, err := domain.Deliveries.Where(domain.Deliveries.ItemID.Eq(row.ID)).Order(domain.Deliveries.ID.Desc()).All(ctx, db)
	check(err)
	if len(deliveries) != 6 || strings.Count(panel, "<li>") != 5 {
		t.Fatal(deliveries, panel)
	}
	rest := panel
	for _, d := range deliveries[:5] {
		_, after, ok := strings.Cut(rest, fmt.Sprintf("<li>%d</li>", d.ID))
		if !ok {
			t.Fatal("delivery order", panel)
		}
		rest = after
	}
	row, err = domain.Items.Where(domain.Items.ID.Eq(row.ID)).First(ctx, db)
	check(err)
	if row.Quantity != 13 {
		t.Fatal(row.Quantity)
	}
}
