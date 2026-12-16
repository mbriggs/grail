package sqlite

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
)

func packInput(index int, field string) string {
	return fmt.Sprintf("%s[%d][%s]", packScope, index, field)
}

func barcodeInput(pack, index int, field string) string {
	return fmt.Sprintf("%s[%d][%s]", packInput(pack, "barcodes_attributes"), index, field)
}

func packShop(t *testing.T) (locationsClient, *countedDB) {
	t.Helper()
	ctx, db := catalog(t)
	if _, err := db.ExecContext(ctx, "INSERT INTO packs(product_id,label,units) VALUES(1,'Pair',2),(1,'Tray',6),(2,'Other',8)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO barcodes(pack_id,code) VALUES(1,'001'),(2,'002'),(3,'003')"); err != nil {
		t.Fatal(err)
	}
	return locationsClient{t: t, h: Stock{DB: db.DB, LabelAt: new(time.Time)}.Locations()}, db
}

func packCases() []url.Values {
	tooMany := url.Values{}
	for i := range 33 {
		tooMany.Set(packInput(i, "label"), "")
	}
	tooManyCodes := url.Values{packInput(1, "id"): {"1"}}
	for i := range maxBarcodes + 1 {
		tooManyCodes.Set(barcodeInput(1, i, "code"), "")
	}
	return []url.Values{
		{packInput(3, "id"): {"3"}, packInput(3, "_destroy"): {"1"}},
		tooMany,
		{packInput(22, "units"): {"-1"}, packInput(22, "label"): {"Tin"}, packInput(1, "id"): {"1"}, packInput(1, "_destroy"): {"0", "1"}},
		{packInput(7, "label"): {"  "}, packInput(7, "units"): {""}, packInput(8, "label"): {"skip"}, packInput(8, "_destroy"): {"1"}},
		{packInput(71, "id"): {"1"}, packInput(71, "units"): {"3"}, packInput(41, "label"): {"Box"}, packInput(41, "units"): {"12"}},
		{packInput(7, "id"): {"1"}, barcodeInput(7, 9, "id"): {"2"}, barcodeInput(7, 9, "_destroy"): {"1"}},
		{packInput(7, "id"): {"1"}, barcodeInput(7, 9, "id"): {"3"}, barcodeInput(7, 9, "code"): {"888"}},
		tooManyCodes,
		{packInput(7, "id"): {"1"}, barcodeInput(7, 99, "code"): {"02x"}, packInput(8, "id"): {"2"}, barcodeInput(8, 12, "id"): {"2"}, barcodeInput(8, 12, "_destroy"): {"1"}},
		{packInput(7, "id"): {"1"}, barcodeInput(7, 99, "code"): {"0007"}, barcodeInput(7, 3, "id"): {"1"}, barcodeInput(7, 3, "code"): {"0001"}},
		{packInput(7, "id"): {"1"}, barcodeInput(7, 5, "id"): {"1"}, barcodeInput(7, 5, "_destroy"): {"1"}, barcodeInput(7, 19, "code"): {" "}},
		{packInput(91, "label"): {"Case"}, packInput(91, "units"): {"24"}, barcodeInput(91, 78, "code"): {"000024"}},
		{packInput(8, "id"): {"2"}, packInput(8, "_destroy"): {"0", "1"}, packInput(53, "id"): {""}, packInput(53, "label"): {"Tin"}, packInput(53, "units"): {"4"}},
	}
}

func TestRailsPacks(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	pg := testdb.Postgres(t)
	c, db := packShop(t)
	var queries []string
	var results []any
	for i, fields := range packCases() {
		v := c.get()
		for k := range v {
			if strings.HasPrefix(k, packScope) {
				delete(v, k)
			}
		}
		for k, raw := range fields {
			v[k] = raw
		}
		queries = append(queries, v.Encode())
		status := []int{409, 409, 422, 303, 303, 409, 409, 409, 422, 303, 303, 303, 303}[i]
		c.post(v, status)
		var rows []byte
		if err := db.QueryRowContext(t.Context(), `SELECT json_group_array(json_array(product_id,label,units,
 json((SELECT json_group_array(code ORDER BY code) FROM barcodes WHERE pack_id=packs.id)))
 ORDER BY product_id,label) FROM packs`).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		results = append(results, []any{status, json.RawMessage(rows)})
	}
	input, err := json.Marshal(queries)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+root+"/activemodel/lib", "-I"+root+"/activerecord/lib", "-I"+root+"/activesupport/lib", "testdata/packs.rb")
	cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+pg.Config().ConnString())
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.CombinedOutput()
	expected, encodeErr := json.Marshal(results)
	if err != nil || encodeErr != nil || !bytes.Equal(bytes.TrimSpace(out), expected) {
		t.Fatalf("Rails %v %s, Go %v %s", err, out, encodeErr, expected)
	}
}

func TestPackEdits(t *testing.T) {
	t.Parallel()
	c, db := packShop(t)
	ctx := t.Context()
	for _, fields := range []url.Values{
		{packInput(2, "id"): {"2"}},
		{packInput(1, "id"): {"3"}},
		{packInput(1, "product_id"): {"2"}},
		{packInput(3, "units"): {"2", "3"}},
		{packInput(0, "_destroy"): {"1", "0"}},
		{packInput(2, "id"): {"-1"}},
		{packScope + "[01][units]": {"4"}},
		packCases()[1],
	} {
		v := c.get()
		for k, raw := range fields {
			v[k] = raw
		}
		c.post(v, 409)
	}
	v := c.get()
	v.Set("product[inventory_count]", "11")
	v.Set(placementKey(0, "aisle"), "East")
	v.Add(packInput(0, "_destroy"), "1")
	v.Set(packInput(1, "units"), "9")
	v.Set(packInput(700000000, "label"), "Tea & <milk>")
	v.Set(packInput(700000000, "units"), "12x")
	body := c.post(v, 422)
	shown := locationValues(t, body)
	if shown.Get(packInput(2, "units")) != "12x" || shown.Get(packInput(2, "label")) != "Tea & <milk>" || !strings.Contains(body, "Enter a whole number.") {
		t.Fatal(body)
	}
	v.Set(packInput(700000000, "units"), "12")
	check := func(want string) {
		t.Helper()
		var got string
		err := db.QueryRowContext(ctx, `SELECT printf('%d/%d/%s/%d/%d/%s',inventory_count,lock_version,
 (SELECT aisle FROM placements WHERE id=1),(SELECT count(*) FROM grail_jobs_pending),
 (SELECT count(*) FROM grail_cable_messages),(SELECT group_concat(label||units,',' ORDER BY id) FROM packs))
 FROM products WHERE id=1`).Scan(&got)
		if err != nil || got != want {
			t.Fatal(got, err)
		}
	}
	check("4/0/4/0/0/Pair2,Tray6,Other8")
	if _, err := db.ExecContext(ctx, "CREATE TRIGGER blocked BEFORE INSERT ON packs BEGIN SELECT RAISE(ABORT,'blocked'); END"); err != nil {
		t.Fatal(err)
	}
	c.post(v, 500)
	check("4/0/4/0/0/Pair2,Tray6,Other8")
	if _, err := db.ExecContext(ctx, "DROP TRIGGER blocked"); err != nil {
		t.Fatal(err)
	}
	c.post(v, 303)
	c.post(v, 409)
	check("11/1/East/1/1/Tray9,Other8,Tea & <milk>12")
}

func TestPackLimit(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	c := locationsClient{t: t, h: Stock{DB: db.DB}.Locations()}
	v := c.get()
	for i := range maxPacks {
		v.Set(packInput(i, "label"), fmt.Sprintf("Box %d", i+1))
		v.Set(packInput(i, "units"), fmt.Sprint(i+1))
	}
	c.post(v, 303)
	// Omitting existing children cannot bypass the shop's catalog limit.
	v = c.get()
	for key := range v {
		if strings.HasPrefix(key, packScope) {
			delete(v, key)
		}
	}
	v.Set(packInput(900, "label"), "Extra")
	v.Set(packInput(900, "units"), "33")
	c.post(v, 409)
	v = c.get()
	v.Add(packInput(31, "_destroy"), "1")
	c.post(v, 303)
	var n, sum, version int
	err := db.QueryRowContext(ctx, "SELECT count(*),sum(units),(SELECT lock_version FROM products WHERE id=1) FROM packs").Scan(&n, &sum, &version)
	if err != nil || n != 31 || sum != 496 || version != 2 {
		t.Fatal(n, sum, version, err)
	}
}

func TestBarcodeEdits(t *testing.T) {
	t.Parallel()
	c, db := packShop(t)
	ctx := t.Context()
	check := func(want string) {
		t.Helper()
		var got string
		err := db.QueryRowContext(ctx, `SELECT printf('%d/%d/%d/%d/%s/%s', inventory_count,lock_version,
 (SELECT count(*) FROM grail_jobs_pending),(SELECT count(*) FROM grail_cable_messages),
 (SELECT group_concat(label,',' ORDER BY id) FROM packs),
 (SELECT group_concat(pack_id||':'||code,',' ORDER BY id) FROM barcodes)) FROM products WHERE id=1`).Scan(&got)
		if err != nil || got != want {
			t.Fatal(got, err)
		}
	}
	const unchanged = "4/0/0/0/Pair,Tray,Other/1:001,2:002,3:003"
	for _, fields := range []url.Values{
		{barcodeInput(0, 0, "id"): {"2"}},
		{barcodeInput(0, 0, "id"): {"3"}, barcodeInput(0, 0, "_destroy"): {"1"}},
		{barcodeInput(0, 5, "id"): {"1"}},
		{barcodeInput(0, 0, "code"): {"1", "2"}},
		{barcodeInput(0, 0, "pack_id"): {"2"}},
		{barcodeInput(0, 0, "_destroy"): {"1", "0"}},
		{barcodeInput(0, 0, "code") + "[extra]": {"7"}},
		{packInput(5, "label"): {"Box"}, packInput(5, "units"): {"2"}, barcodeInput(5, 1, "id"): {"1"}},
		packCases()[7],
	} {
		v := c.get()
		for k, raw := range fields {
			v[k] = raw
		}
		c.post(v, 409)
	}
	check(unchanged)
	v := c.get()
	v.Set("product[inventory_count]", "11")
	v.Set(packInput(0, "label"), "Double")
	v.Add(barcodeInput(0, 0, "_destroy"), "1")
	v.Set(barcodeInput(1, 0, "code"), "004")
	const sparse = 700000000
	v.Set(barcodeInput(1, sparse, "code"), "0&<x>")
	body := c.post(v, 422)
	if locationValues(t, body).Get(barcodeInput(1, 1, "code")) != "0&<x>" || !strings.Contains(body, "Enter 1 to 32 digits.") {
		t.Fatal(body)
	}
	check(unchanged)
	v.Set(barcodeInput(1, sparse, "code"), "0005")
	if _, err := db.ExecContext(ctx, "CREATE TRIGGER reject_code BEFORE INSERT ON barcodes BEGIN SELECT RAISE(ABORT,'blocked'); END"); err != nil {
		t.Fatal(err)
	}
	c.post(v, 500)
	check(unchanged)
	if _, err := db.ExecContext(ctx, "DROP TRIGGER reject_code"); err != nil {
		t.Fatal(err)
	}
	c.post(v, 303)
	c.post(v, 409)
	check("11/1/1/1/Double,Tray,Other/2:004,3:003,2:0005")
}

func TestBarcodeLimit(t *testing.T) {
	t.Parallel()
	c, db := packShop(t)
	v := c.get()
	for i := 1; i < maxBarcodes; i++ {
		v.Set(barcodeInput(0, i, "code"), fmt.Sprintf("%04d", i))
	}
	c.post(v, 303)
	// Omit the existing barcodes to stay under the submission limit.
	v = c.get()
	for k := range v {
		if strings.HasPrefix(k, packInput(0, "barcodes_attributes")) {
			delete(v, k)
		}
	}
	v.Set(barcodeInput(0, 91, "code"), "90")
	c.post(v, 409)
	// The second pack has its own capacity and may use the same index.
	delete(v, barcodeInput(0, 91, "code"))
	v.Set(barcodeInput(1, 91, "code"), "90")
	c.post(v, 303)
	var total, version, jobs, messages int
	err := db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM barcodes),lock_version,
 (SELECT count(*) FROM grail_jobs_pending),(SELECT count(*) FROM grail_cable_messages) FROM products WHERE id=1`).Scan(&total, &version, &jobs, &messages)
	if err != nil || total != maxBarcodes+3 || version != 2 || jobs != 0 || messages != 0 {
		t.Fatal(total, version, jobs, messages, err)
	}
}
