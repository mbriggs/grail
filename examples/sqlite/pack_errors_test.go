package sqlite

import (
	"encoding/json"
	"maps"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"golang.org/x/net/html"
)

func (c locationsClient) postJSON(v url.Values, status int) map[string][]string {
	c.t.Helper()
	r := httptest.NewRequestWithContext(c.t.Context(), "POST", locationPath, strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept", "application/json")
	r.AddCookie(c.cookie)
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	if w.Code != status || w.Header().Get("Vary") != "Accept" {
		c.t.Fatalf("want %d got %d: %v %s", status, w.Code, w.Header(), w.Body)
	}
	if status == 204 && w.Body.Len() == 0 {
		return nil
	}
	var messages map[string][]string
	if w.Header().Get("Content-Type") != "application/json" || json.Unmarshal(w.Body.Bytes(), &messages) != nil {
		c.t.Fatal(w.Header(), w.Body)
	}
	return messages
}

// Read the actual redisplayed control paths independently of the binder.
func invalidPackControls(t *testing.T, body string) []string {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	path := regexp.MustCompile(`^product\[packs_attributes\](\[[0-9]+\])(?:\[barcodes_attributes\](\[[0-9]+\]))?\[(\w+)\]$`)
	var fields []string
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode || n.Data != "input" {
			continue
		}
		var name, invalid string
		for _, a := range n.Attr {
			switch a.Key {
			case "name":
				name = a.Val
			case "aria-invalid":
				invalid = a.Val
			}
		}
		if invalid != "true" {
			continue
		}
		m := path.FindStringSubmatch(name)
		if m == nil {
			t.Fatal(name)
		}
		field := "packs" + m[1]
		if m[2] != "" {
			field += ".barcodes" + m[2]
		}
		fields = append(fields, field+"."+m[3])
	}
	slices.Sort(fields)
	return fields
}

func TestRailsIndexedErrors(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	pg := testdb.Postgres(t)
	c, _ := packShop(t)
	var queries []string
	var association, submitted []any
	for _, fields := range []url.Values{
		{packInput(7, "id"): {"2"}, packInput(7, "label"): {""}},
		{packInput(1, "label"): {" "}, packInput(4, "_destroy"): {"1"}, packInput(8, "label"): {"Box"}, packInput(8, "units"): {"-1"}},
		{packInput(2, "id"): {"2"}, barcodeInput(2, 1, "code"): {"bad"}, packInput(9, "id"): {"1"}, packInput(9, "_destroy"): {"1"}},
		{packInput(1, "id"): {"1"}, barcodeInput(1, 1, "code"): {" "}, barcodeInput(1, 2, "id"): {"1"}, barcodeInput(1, 2, "_destroy"): {"1"}, barcodeInput(1, 5, "code"): {"bad"}},
		{packInput(1, "id"): {"2"}, packInput(1, "label"): {""}, packInput(2, "id"): {"1"}, barcodeInput(2, 1, "id"): {"1"}, barcodeInput(2, 1, "code"): {"bad"}},
	} {
		v := c.get()
		for k := range v {
			if strings.HasPrefix(k, packScope) {
				delete(v, k)
			}
		}
		maps.Copy(v, fields)
		queries = append(queries, v.Encode())
		association = append(association, invalidPackControls(t, c.post(v, 422)))
		submitted = append(submitted, slices.Sorted(maps.Keys(c.postJSON(v, 422))))
	}
	for mode, expected := range map[string][]any{"association": association, "submitted": submitted} {
		compareActiveRecord(t, root, pg.Config().ConnString(), "pack_errors.rb", append([]string{mode}, queries...), expected)
	}
}

func TestSubmittedErrors(t *testing.T) {
	t.Parallel()
	c, db := packShop(t)
	v := c.get()
	v.Set("product[inventory_count]", "11")
	// The unenhanced form includes all three warehouses, even the empty slot.
	movePlacement(v, 0, 700000000)
	v.Set(placementKey(700000000, "aisle"), "")
	v.Add(packInput(0, "_destroy"), "1")
	v.Set(packInput(1, "units"), "bad")
	v.Set(barcodeInput(1, 2, "code"), "")
	v.Set(barcodeInput(1, 100000000, "code"), "private")
	want := map[string]string{
		"placements[2].aisle":       "Enter an aisle or select Remove.",
		"packs[1].units":            "Enter a whole number.",
		"packs[1].barcodes[2].code": "Enter 1 to 32 digits.",
	}
	got := c.postJSON(v, 422)
	if len(got) != len(want) {
		t.Fatal(got)
	}
	for key, msg := range want {
		if !slices.Equal(got[key], []string{msg}) {
			t.Fatalf("want %s for %s, got %v", msg, key, got)
		}
	}
	check := func(want string) {
		t.Helper()
		var state string
		err := db.QueryRowContext(t.Context(), `SELECT printf('%d/%d/%s/%s/%d/%d',inventory_count,lock_version,
 (SELECT group_concat(label,',' ORDER BY id) FROM packs),
 (SELECT group_concat(pack_id||':'||code,',' ORDER BY id) FROM barcodes),
 (SELECT count(*) FROM grail_jobs_pending),(SELECT count(*) FROM grail_cable_messages)) FROM products WHERE id=1`).Scan(&state)
		if err != nil || state != want {
			t.Fatal(state, err)
		}
	}
	check("4/0/Pair,Tray,Other/1:001,2:002,3:003/0/0")
	v.Set(placementKey(700000000, "aisle"), "East")
	v.Set(packInput(1, "units"), "12")
	v.Set(barcodeInput(1, 100000000, "code"), "0005")
	r := httptest.NewRequestWithContext(t.Context(), "POST", locationPath, strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept", "image/png")
	r.AddCookie(c.cookie)
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	if w.Code != 406 {
		t.Fatal(w.Code)
	}
	check("4/0/Pair,Tray,Other/1:001,2:002,3:003/0/0")
	c.postJSON(v, 204)
	check("11/1/Tray,Other/2:002,3:003,2:0005/1/1")
}
