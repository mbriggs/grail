package sqlite

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
)

func (c photoClient) currentPhoto(id string) string {
	c.t.Helper()
	page := c.request("GET", "/products/"+id+"/photo", "staff", "", nil, 200)
	match := regexp.MustCompile(`name="current" value="([^"]+)"`).FindStringSubmatch(page.Body.String())
	if match == nil {
		c.t.Fatal("no edit grant for attached photo")
	}
	return match[1]
}

func TestRailsPhotoEdits(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	pg := testdb.Postgres(t)
	p, reader := photoShop(t)
	other := p.upload(t, 32)
	other.Caption = "Private"
	p.attach(t, 2, other)
	c := newPhotoClient(t, p)
	data := samplePNG(t, 16)
	info := photoInfo(data)
	ticket := c.reserve(info, 200)
	c.request("PUT", ticket.Direct.URL, "", info.Media, data, 204)
	var queries []string
	var results []any
	for _, step := range []struct {
		fields url.Values
		name   string
		status int
	}{
		{name: "Missing", fields: url.Values{"id": {"2"}, "caption": {"missing"}}, status: 409},
		{name: "Created", fields: url.Values{"caption": {"First"}}, status: 303},
		{name: "Edited", fields: url.Values{"caption": {"Second"}}, status: 303},
		{name: "Same", fields: url.Values{"id": {"1"}, "caption": {"Third"}}, status: 303},
		{name: "Conflict", fields: url.Values{"id": {"2"}, "caption": {"Fourth"}}, status: 303},
		{name: "Keep", fields: url.Values{"_destroy": {"0"}}, status: 303},
		{name: "Invalid", fields: url.Values{"caption": {strings.Repeat("x", 1025)}}, status: 422},
		{name: "Clear", fields: url.Values{"caption": {""}}, status: 303},
		{name: "Removed", fields: url.Values{"_destroy": {"1"}, "caption": {strings.Repeat("x", 1025)}}, status: 303},
	} {
		form := url.Values{"name": {step.name}}
		for k, v := range step.fields {
			form["product[photo_attributes]["+k+"]"] = v
		}
		queries = append(queries, form.Encode())
		if ticket.ID != "" {
			form.Set("photo", ticket.ID)
		} else {
			form.Set("current", c.currentPhoto("1"))
		}
		w := c.request("POST", "/products/1/photo", "staff", "application/x-www-form-urlencoded", []byte(form.Encode()), step.status)
		if w.Code == 303 {
			ticket.ID = ""
		}
		var name string
		var rows []byte
		if err := record.ScanRow(t.Context(), reader.DB, `SELECT name,(SELECT json_group_array(json_array(product_id,caption) ORDER BY product_id) FROM product_photos) FROM products WHERE id=1`, nil, &name, &rows); err != nil {
			t.Fatal(err)
		}
		results = append(results, []any{w.Code, name, json.RawMessage(rows)})
	}
	compareActiveRecord(t, root, pg.Config().ConnString(), "photo_edit.rb", queries, results)
}

func compareActiveRecord(t *testing.T, root, dsn, script string, queries []string, results []any) {
	t.Helper()
	out := runActiveRecord(t, root, dsn, script, queries)
	expected, err := json.Marshal(results)
	if err != nil || !bytes.Equal(bytes.TrimSpace(out), expected) {
		t.Fatalf("Rails %s, Go %v %s", out, err, expected)
	}
}

func runActiveRecord(t *testing.T, root, dsn, script string, queries any) []byte {
	t.Helper()
	input, err := json.Marshal(queries)
	if err != nil {
		t.Fatal(err)
	}
	cmd := testcases.Ruby(t.Context(), "-I"+root+"/activemodel/lib", "-I"+root+"/activerecord/lib", "-I"+root+"/activesupport/lib", "testdata/"+script)
	cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+dsn)
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Rails %v %s", err, out)
	}
	return out
}

func TestPhotoEditRollback(t *testing.T) {
	t.Parallel()
	p, reader := photoShop(t)
	photo := p.upload(t, 32)
	photo.Caption = "Original"
	preview := p.attach(t, 1, photo)
	c := newPhotoClient(t, p)
	const prefix = "product[photo_attributes]"
	const path = "/products/1/photo"
	form := url.Values{"name": {"New"}, "current": {c.currentPhoto("1")}}
	post := func(status int) {
		t.Helper()
		c.request("POST", path, "staff", "application/x-www-form-urlencoded", []byte(form.Encode()), status)
	}
	form.Set("remove", "1")
	post(422)
	form.Del("remove")
	for _, field := range []string{"[id]", "[_destroy]"} {
		form[prefix+field] = []string{"1", "2"}
		post(422)
		form.Del(prefix + field)
	}
	var body bytes.Buffer
	m := multipart.NewWriter(&body)
	for k := range form {
		if err := m.WriteField(k, form.Get(k)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.CreateFormFile(prefix+"[caption]", "unexpected.txt"); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	c.request("POST", path, "staff", m.FormDataContentType(), body.Bytes(), 422)
	form.Set(prefix+"[id]", "2")
	post(303)
	form.Set("current", c.currentPhoto("1"))
	form.Set("name", "Lost")
	form.Set(prefix+"[_destroy]", "1")
	exec := func(sql string) {
		t.Helper()
		if _, err := p.DB.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TRIGGER block_photo AFTER DELETE ON product_photos BEGIN SELECT RAISE(ABORT,'blocked'); END`)
	post(500)
	var name, caption string
	var version int
	if err := record.ScanRow(t.Context(), reader.DB, `SELECT name,lock_version,caption FROM products JOIN product_photos ON product_id=products.id WHERE products.id=1`, nil, &name, &version, &caption); err != nil || name != "New" || version != 1 || caption != "Original" {
		t.Fatal(name, version, caption, err)
	}
	c.request("GET", preview, "", "", nil, 200)
	exec("DROP TRIGGER block_photo")
	replacement := p.attach(t, 1, p.upload(t, 48))
	post(409)
	form.Del(prefix + "[_destroy]")
	post(409)
	c.request("GET", replacement, "", "", nil, 200)
}
