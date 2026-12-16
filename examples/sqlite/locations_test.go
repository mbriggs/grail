package sqlite

import (
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"golang.org/x/net/html"
)

const locationPath = "/products/1/locations"

type locationsClient struct {
	t      *testing.T
	h      http.Handler
	cookie *http.Cookie
}

func (c *locationsClient) get() url.Values {
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, httptest.NewRequestWithContext(c.t.Context(), "GET", locationPath, nil))
	if w.Code != 200 {
		c.t.Fatal(w.Code, w.Body)
	}
	c.cookie = w.Result().Cookies()[0]
	return locationValues(c.t, w.Body.String())
}

func locationValues(t *testing.T, body string) url.Values {
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	v := url.Values{}
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode || n.Data != "input" {
			continue
		}
		attrs := map[string]string{}
		for _, a := range n.Attr {
			attrs[a.Key] = a.Val
		}
		if attrs["type"] != "checkbox" {
			v.Add(attrs["name"], attrs["value"])
		}
	}
	return v
}

func (c locationsClient) post(v url.Values, want int) string {
	c.t.Helper()
	r := httptest.NewRequestWithContext(c.t.Context(), "POST", locationPath, strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(c.cookie)
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	if w.Code != want {
		c.t.Fatalf("want %d got %d: %s", want, w.Code, w.Body)
	}
	return w.Body.String()
}

func placementKey(index int, col string) string {
	return fmt.Sprintf("product[placements_attributes][%d][%s]", index, col)
}

func movePlacement(v url.Values, from, to int) {
	for _, field := range []string{"original", "id", "aisle", "_destroy"} {
		key := placementKey(from, field)
		if v.Has(key) {
			v[placementKey(to, field)] = v[key]
			v.Del(key)
		}
	}
}

func TestSparseLocations(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	c := locationsClient{t: t, h: Stock{DB: db.DB}.Locations()}
	for _, index := range []string{"", "00", "-1", "0][id", "1.5"} {
		v := c.get()
		for key, values := range v {
			if strings.HasPrefix(key, "product[placements_attributes][0]") {
				v[strings.Replace(key, "[0]", "["+index+"]", 1)] = values
				v.Del(key)
			}
		}
		c.post(v, 409)
	}
	for _, i := range []int{0, 1} {
		v := c.get()
		v.Set(placementKey(50, "original"), v.Get(placementKey(i, "original")))
		v.Set(placementKey(50, "aisle"), "other")
		if i == 0 {
			v.Set(placementKey(50, "id"), "1")
		}
		c.post(v, 409)
	}
	v := c.get()
	// Warehouse order can change without touching this product.
	if _, err := db.ExecContext(ctx, "INSERT INTO warehouses VALUES ('AU','D')"); err != nil {
		t.Fatal(err)
	}
	movePlacement(v, 0, 700000000)
	movePlacement(v, 1, 0)
	v.Set(placementKey(700000000, "aisle"), "new")
	v.Set(placementKey(0, "aisle"), "  ")
	v.Add(placementKey(2, "aisle"), "repeated")
	body := c.post(v, 422)
	if !strings.Contains(body, "Submit only one value.") {
		t.Fatal(body)
	}
	redisplayed := locationValues(t, body)
	if redisplayed.Get(placementKey(1, "aisle")) != "new" || redisplayed.Get(placementKey(2, "aisle")) != "  " || redisplayed.Get(placementKey(3, "id")) != "2" {
		t.Fatal(redisplayed)
	}
	v.Set(placementKey(2, "aisle"), "1")
	c.post(v, 303)
	c.post(v, 409)
	var state string
	err := db.QueryRowContext(ctx, `SELECT group_concat(region||warehouse_code||':'||aisle,',' ORDER BY id) FROM placements`).Scan(&state)
	if err != nil || state != "caA:new,USB:1,CAA:2" {
		t.Fatal(state, err)
	}
}

func TestLocationFileCollisions(t *testing.T) {
	t.Parallel()
	_, db := catalog(t)
	c := locationsClient{t: t, h: Stock{DB: db.DB}.Locations()}
	before := c.get()
	for _, key := range []string{"product[inventory_count]", "product[lock_version]", placementKey(0, "original"), placementKey(0, "id"), placementKey(0, "aisle"), placementKey(0, "_destroy"), placementKey(99, "aisle"), packInput(88, "units"), packInput(0, "id"), barcodeInput(99, 1, "code"), barcodeInput(0, 0, "id")} {
		v := c.get()
		v.Set("product[inventory_count]", "10")
		v.Set(placementKey(0, "aisle"), "new")
		var body strings.Builder
		form := multipart.NewWriter(&body)
		for name, values := range v {
			for _, value := range values {
				if err := form.WriteField(name, value); err != nil {
					t.Fatal(err)
				}
			}
		}
		if _, err := form.CreateFormFile(key, "other.txt"); err != nil {
			t.Fatal(err)
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequestWithContext(t.Context(), "POST", locationPath, strings.NewReader(body.String()))
		r.Header.Set("Content-Type", form.FormDataContentType())
		r.AddCookie(c.cookie)
		w := httptest.NewRecorder()
		c.h.ServeHTTP(w, r)
		if w.Code != 400 {
			t.Fatalf("file under %s: got %d", key, w.Code)
		}
	}
	after := c.get()
	before.Del("authenticity_token")
	after.Del("authenticity_token")
	if !reflect.DeepEqual(before, after) {
		t.Fatal("rejected files changed location form", before, after)
	}
}

func TestLocationEdits(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	var changes []StockChange
	s := Stock{DB: db.DB, LabelAt: new(time.Time), OnChange: func(c StockChange) { changes = append(changes, c) }}
	c := locationsClient{t: t, h: s.Locations()}
	const count = "product[inventory_count]"
	v := c.get()
	if v.Get(placementKey(0, "id")) != "1" || v.Get(placementKey(2, "id")) != "2" {
		t.Fatal(v)
	}
	for _, key := range []string{placementKey(0, "id"), placementKey(2, "id"), placementKey(1, "id"), placementKey(51, "id")} {
		bad := c.get()
		bad.Set(count, "10")
		bad.Set(key, "3") // belongs to product 2
		c.post(bad, 409)
	}
	v = c.get()
	v.Set(placementKey(2, "id"), "1")
	c.post(v, 409)
	v = c.get()
	v.Add(placementKey(0, "id"), "1")
	c.post(v, 409)
	v = c.get()
	v.Add(placementKey(0, "aisle"), "extra")
	if !strings.Contains(c.post(v, 422), "Submit only one value.") {
		t.Fatal("missing repeated scalar error")
	}
	v = c.get()
	v.Set(count, "7")
	v.Set(placementKey(0, "aisle"), "9")
	v.Set(placementKey(1, "aisle"), "6")
	movePlacement(v, 1, 73)
	v.Add(placementKey(2, "_destroy"), "1")
	// The last write can fail after the stock, broadcast, label and two child writes.
	_, err := db.ExecContext(ctx, `CREATE TRIGGER keep_placement BEFORE DELETE ON placements
 BEGIN SELECT RAISE(ABORT,'in use'); END`)
	if err != nil {
		t.Fatal(err)
	}
	c.post(v, 500)
	assertState := func(stock, version int, aisles string, events int) {
		t.Helper()
		var qty, rev, jobs, messages int
		var actual string
		err := db.QueryRowContext(ctx, `SELECT inventory_count,lock_version,
 (SELECT group_concat(aisle,',' ORDER BY product_id,region COLLATE NOCASE,warehouse_code) FROM placements),
 (SELECT count(*) FROM grail_jobs_pending),(SELECT count(*) FROM grail_cable_messages)
 FROM products WHERE id=1`).Scan(&qty, &rev, &actual, &jobs, &messages)
		if err != nil || qty != stock || rev != version || actual != aisles || jobs != events || messages != events || len(changes) != events {
			t.Fatal(qty, rev, actual, jobs, messages, changes, err)
		}
	}
	assertState(4, 0, "4,1,2", 0)
	if _, err := db.ExecContext(ctx, "DROP TRIGGER keep_placement"); err != nil {
		t.Fatal(err)
	}
	c.post(v, 303)
	c.post(v, 409)
	assertState(7, 1, "9,6,2", 1)
	v = c.get()
	for key := range v {
		if strings.HasPrefix(key, "product[placements_attributes][0]") {
			delete(v, key)
		}
	}
	v.Set(placementKey(1, "aisle"), "8")
	c.post(v, 303)
	assertState(7, 2, "9,8,2", 1)
	c.post(c.get(), 303)
	assertState(7, 2, "9,8,2", 1)
	v = c.get()
	if err := AssignAisles(ctx, db.DB, inventory.Warehouse{Region: "CA", Code: "A"}, map[int64]string{1: "17"}); err != nil {
		t.Fatal(err)
	}
	c.post(v, 409)
	assertState(7, 2, "17,8,2", 1)
}

func TestBrowserLocations(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	_, db := catalog(t)
	server := httptest.NewServer(Stock{DB: db.DB, LabelAt: new(time.Time)}.Locations())
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "node", "testdata/locations.mjs", server.URL+locationPath).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var n int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM grail_jobs_pending").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestRailsLocations(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	pg := testdb.Postgres(t)
	ctx, db := catalog(t)
	client := locationsClient{t: t, h: Stock{DB: db.DB}.Locations()}
	v := client.get()
	submitted := url.Values{}
	for key, values := range v {
		if strings.HasPrefix(key, "product[placements_attributes]") && !strings.HasSuffix(key, "[original]") {
			submitted[key] = values
		}
	}
	movePlacement(submitted, 1, 73)
	movePlacement(submitted, 2, 11)
	v.Set("product[inventory_count]", "9")
	v.Set(placementKey(0, "aisle"), "Upper")
	v.Set(placementKey(1, "aisle"), "Lower")
	movePlacement(v, 1, 73)
	v.Add(placementKey(2, "_destroy"), "1")
	movePlacement(v, 2, 11)
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+root+"/activemodel/lib", "-I"+root+"/activerecord/lib", "-I"+root+"/activesupport/lib", "-I"+root+"/actionview/lib", "-I"+root+"/actionpack/lib", "testdata/locations.rb")
	cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+pg.Config().ConnString())
	cmd.Stdin = strings.NewReader(v.Encode())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var form string
	var count int
	var pairs [][]any
	if err := json.Unmarshal(out, &[]any{&form, &count, &pairs}); err != nil {
		t.Fatal(err, string(out))
	}
	if want := locationValues(t, form); !reflect.DeepEqual(submitted, want) {
		t.Fatal(submitted, want, form)
	}
	client.post(v, 303)
	p, err := inventory.Products.Find(ctx, db, 1)
	if err != nil || p.InventoryCount != int64(count) {
		t.Fatal(p, err, count)
	}
	l := inventory.Placements
	rows, err := l.Order(l.ProductID.Asc(), l.Aisle.Asc()).All(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	var got [][]any
	for _, row := range rows {
		got = append(got, []any{float64(row.ProductID), row.Aisle})
	}
	if !reflect.DeepEqual(got, pairs) {
		t.Fatal(got, pairs)
	}
}

func BenchmarkLocationBinding(b *testing.B) {
	ctx, db := catalog(b)
	var initial locationPage
	product, err := initial.load(ctx, db, 1)
	if err != nil {
		b.Fatal(err)
	}
	v := url.Values{"product[inventory_count]": {"7"}, "product[lock_version]": {"0"}}
	for i, row := range initial.Rows {
		v.Set(placementKey(i, "original"), row.Original)
		v.Set(placementKey(i, "aisle"), "B")
		if row.Existing {
			v.Set(placementKey(i, "id"), fmt.Sprint(row.ID))
			v.Set(placementKey(i, "_destroy"), "0")
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		page := locationPage{Rows: append([]locationRow(nil), initial.Rows...)}
		if err := page.bind(product, v); err != nil || page.count != 7 || !page.Rows[1].change {
			b.Fatal(err)
		}
	}
}
