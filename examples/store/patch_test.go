package main

import (
	"mime/multipart"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/examples/store/web"
)

func TestProductPatch(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	products := inventory.Products
	old, err := products.Create(ctx, db, products.Name.Set(" Tea "), products.InventoryCount.Set(0))
	check(t, err)
	check(t, inventory.Subscribe(ctx, db, old.ID, "buyer@example.org"))
	b := browser{handler: web.Routes(db)}
	b.request(t, "GET", "/products/1/edit", nil, 200)
	const path = "/api/products/1"
	submit := func(media, body, token string, status int) {
		t.Helper()
		r := httptest.NewRequest("PATCH", path, strings.NewReader(body))
		r.ContentLength = -1 // Exercise the streaming body limit.
		r.Header.Set("Content-Type", media)
		r.Header.Set("X-CSRF-Token", token)
		for _, cookie := range b.cookies {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		b.handler.ServeHTTP(w, r)
		if w.Code != status || status == 204 && w.Body.Len() != 0 {
			t.Fatalf("%.128q: got %d %q, want %d", body, w.Code, w.Body, status)
		}
	}
	send := func(body, token string, status int) {
		t.Helper()
		submit("application/json", body, token, status)
	}
	assertState := func(name string, count int32, version int64, jobs int) {
		t.Helper()
		row, err := products.Find(ctx, db, old.ID)
		check(t, err)
		var pending int
		check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending").Scan(&pending))
		if row.Name != name || row.InventoryCount != count || row.LockVersion != version || pending != jobs {
			t.Fatalf("got %+v, %d jobs", row, pending)
		}
	}
	send(`{"version":0,"inventory_count":2}`, "", 403)
	send(strings.Repeat(" ", 65536)+`{"version":0,"inventory_count":2}`, b.token, 413)
	for _, body := range []string{
		`[]`, `null`, `{"version":0,"inventory_count":2,"` + "\xff" + `":0}`,
		`{"inventory_count":2}`, `{"version":null,"inventory_count":2}`,
		`{"version":0,"name":"Tea","\u006eame":"Coffee"}`,
		`{"version":0,"version":1,"inventory_count":1}`,
		`{"version":0,"inventory_count":1}{}`, `{"version":0,`,
	} {
		send(body, b.token, 400)
	}
	for _, body := range []string{
		`{"version":0,"lock_version":1}`, `{"version":0,"name":null,"inventory_count":1}`,
		`{"version":0,"name":"Coffee","inventory_count":-1}`,
		`{"version":0,"name":"Coffee","inventory_count":"2"}`,
		`{"version":0,"name":" ","inventory_count":1}`,
	} {
		send(body, b.token, 422)
	}
	b.request(t, "PATCH", path+"?product[name]=ignored", url.Values{"version": {"0"}, "product[inventory_count]": {"0", "1"}}, 422)
	submit("text/plain", "name=Ignored", b.token, 415)
	for _, key := range []string{"product[name]", "product[inventory_count]"} {
		var body strings.Builder
		form := multipart.NewWriter(&body)
		check(t, form.WriteField("version", "0"))
		check(t, form.WriteField("product[inventory_count]", "2"))
		_, err := form.CreateFormFile(key, "value.txt")
		check(t, err)
		check(t, form.Close())
		submit(form.FormDataContentType(), body.String(), b.token, 422)
	}
	assertState(" Tea ", 0, 0, 0)
	send(`{"version":0,"inventory_count":2,"id":42,"lock_version":42}`, b.token, 204)
	send(`{"version":0,"name":"Stale"}`, b.token, 409)
	assertState(" Tea ", 2, 1, 1)
	b.request(t, "PATCH", path+"?product[inventory_count]=4", url.Values{"version": {"1"}, "product[name]": {" Coffee "}}, 204)
	assertState("Coffee", 2, 2, 1)
	b.request(t, "PATCH", path, url.Values{"version": {"2"}, "product[inventory_count]": {"0"}}, 204)
	send(`{"version":3,"inventory_count":0}`, b.token, 204)
	send(`{"version":2,"inventory_count":9}`, b.token, 409)
	assertState("Coffee", 0, 3, 1)
}
