package main

import (
	"mime/multipart"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/examples/store/web"
	"github.com/mbriggs/grail/record/pg"
)

func TestProductPatch(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	records := pg.Wrap(db)
	products := inventory.Products
	old, err := products.Create(ctx, records, products.Name.Set(" Tea "), products.InventoryCount.Set(0))
	check(t, err)
	check(t, inventory.Subscribe(ctx, records, old.ID, "buyer@example.org"))
	b := browser{handler: web.Routes(records)}
	b.request(t, "GET", "/products/1/edit", nil, 200)
	const path = "/api/products/1"
	submit := func(media, body, token, accept string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "PATCH", path, strings.NewReader(body))
		r.ContentLength = -1 // Exercise the streaming body limit.
		r.Header.Set("Content-Type", media)
		if accept != "" {
			r.Header.Set("Accept", accept)
		}
		r.Header.Set("X-CSRF-Token", token)
		for _, cookie := range b.cookies {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		b.handler.ServeHTTP(w, r)
		if w.Code != status || status == 204 && w.Body.Len() != 0 {
			t.Fatalf("%.128q: got %d %q, want %d", body, w.Code, w.Body, status)
		}
		return w
	}
	send := func(body, token string, status int) {
		t.Helper()
		submit("application/json", body, token, "", status)
	}
	assertState := func(name string, count int32, version int64, jobs int) {
		t.Helper()
		row, err := products.Find(ctx, records, old.ID)
		check(t, err)
		var pending int
		check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending").Scan(&pending))
		if row.Name != name || row.InventoryCount != count || row.LockVersion != version || pending != jobs {
			t.Fatalf("got %+v, %d jobs", row, pending)
		}
	}
	send(`{"version":0,"inventory_count":2}`, "", 403)
	plain := submit("application/json", "{}", b.token, "text/plain", 400)
	if plain.Body.String() != "Invalid edit version.\n" || plain.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(plain.Header(), plain.Body)
	}
	send(strings.Repeat(" ", 65536)+`{"version":0,"inventory_count":2}`, b.token, 413)
	for _, body := range []string{
		`[]`, `null`, `{"version":0,"inventory_count":2,"` + "\xff" + `":0}`,
		`{"inventory_count":2}`, `{"version":null,"inventory_count":2}`,
		`{"version":"0","inventory_count":2}`, `{"version":0.0,"inventory_count":2}`,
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
	submit("text/plain", "name=Ignored", b.token, "", 415)
	for _, key := range []string{"product[name]", "product[inventory_count]"} {
		var body strings.Builder
		form := multipart.NewWriter(&body)
		check(t, form.WriteField("version", "0"))
		check(t, form.WriteField("product[inventory_count]", "2"))
		_, err := form.CreateFormFile(key, "value.txt")
		check(t, err)
		check(t, form.Close())
		submit(form.FormDataContentType(), body.String(), b.token, "", 422)
	}
	const jsonType = "application/json"
	for _, tc := range []struct {
		media, body string
		want        string
		status      int
	}{
		{media: jsonType, body: `{"version":0,"name":" ","inventory_count":-1}`, status: 422, want: `{"inventory_count":["Stock cannot be negative."],"name":["Enter a product name."]}`},
		{media: jsonType, body: `{"version":0,"name":null,"inventory_count":"private"}`, status: 422, want: `{"inventory_count":["Invalid value."],"name":["Invalid value."]}`},
		{media: jsonType, body: `{"version":0,"id":42}`, status: 422, want: `{"base":["Expected permitted fields."]}`},
		{media: "application/x-www-form-urlencoded", body: "version=0&product[name]=+", status: 422, want: `{"name":["Enter a product name."]}`},
		{media: jsonType, body: `{"version":0,`, status: 400, want: `{"base":["Invalid product edit."]}`},
		{media: jsonType, body: `{"name":"Coffee"}`, status: 400, want: `{"base":["Invalid edit version."]}`},
		{media: jsonType, body: `{"version":1,"inventory_count":2}`, status: 409, want: `{"base":["Product changed."]}`},
		{media: "text/plain", body: "name=Ignored", status: 415, want: `{"base":["Expected JSON or form data."]}`},
	} {
		w := submit(tc.media, tc.body, b.token, "text/plain;q=0.5, application/json", tc.status)
		if w.Header().Get("Vary") != "Accept" || w.Header().Get("Content-Type") != jsonType || w.Body.String() != tc.want+"\n" {
			t.Fatalf("patch %s: %v %q", tc.body, w.Header(), w.Body)
		}
	}
	for _, accept := range []string{"", "application/json;q=0, */*"} {
		w := submit(jsonType, `{"version":0,"inventory_count":-1}`, b.token, accept, 422)
		if w.Body.String() != "inventory_count: Stock cannot be negative.\n" {
			t.Fatal(w.Body)
		}
	}
	submit(jsonType, `{"version":0,"inventory_count":2}`, b.token, "image/png", 406)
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
