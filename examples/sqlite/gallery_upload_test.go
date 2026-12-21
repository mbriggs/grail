package sqlite

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/web/webtest"
)

func TestBrowserGalleryUpload(t *testing.T) {
	t.Run("disk", func(t *testing.T) { browserGalleryUpload(t, false) })
	t.Run("bucket", func(t *testing.T) { browserGalleryUpload(t, true) })
}

func browserGalleryUpload(t *testing.T, remote bool) {
	pw := testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	rails := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	g, b := galleryShop(t)
	if remote {
		galleryStorage(t, &g)
	}
	editor, err := g.UploadForm(make([]byte, 32), func(r *http.Request, id int64) string {
		if r.Header.Get("X-Revoked") != "" {
			return ""
		}
		return "staff"
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	for name, file := range map[string]string{
		"trix.css":         filepath.Join(pw, "../trix/dist/trix.css"),
		"trix.js":          filepath.Join(pw, "../trix/dist/trix.umd.js"),
		"activestorage.js": filepath.Join(rails, "activestorage/app/assets/javascripts/activestorage.js"),
	} {
		mux.HandleFunc("GET /assets/"+name, func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, file) })
	}
	mux.Handle("/", editor)
	server := httptest.NewServer(mux)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	out, err := testcases.Node(ctx, "testdata/gallery_upload.mjs", server.URL+galleryPath, base64.StdEncoding.EncodeToString(samplePNG(t, 256))).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	row, err := inventory.Products.Find(ctx, sqlite.Wrap(b.DB), 1)
	if err != nil || row.LockVersion != 2 || strings.Contains(row.Gallery, "upload:") || strings.Contains(row.Gallery, "/preview/") {
		t.Fatal(row, err)
	}
	cmd := testcases.Ruby(ctx, "-I"+rails+"/activesupport/lib", "-I"+rails+"/actiontext/lib", "-I"+rails+"/activemodel/lib", "testdata/gallery.rb", "form")
	cmd.Stdin = strings.NewReader(string(out))
	converted, err := cmd.CombinedOutput()
	var ruby [3]string
	if err != nil || json.Unmarshal(converted, &ruby) != nil || canonicalGallery(t, ruby[0]) != row.Gallery {
		t.Fatalf("Action Text conversion: %v: %s", err, converted)
	}
	html, err := g.Render(ctx, row.Gallery)
	if err != nil || !strings.Contains(html.Text, "New tea") || html.Text != ruby[1] {
		t.Fatal(html, err)
	}
}

func TestGalleryUpload(t *testing.T)       { galleryUpload(t, false) }
func TestRemoteGalleryUpload(t *testing.T) { galleryUpload(t, true) }
func galleryUpload(t *testing.T, remote bool) {
	t.Parallel()
	ctx := t.Context()
	g, b := galleryShop(t)
	var store *bucket
	if remote {
		store = galleryStorage(t, &g)
	}
	visible := true
	g.Visible = func(int64) bool { return visible }
	handler, err := g.UploadForm(make([]byte, 32), func(r *http.Request, _ int64) string { return r.Header.Get("Editor") })
	if err != nil {
		t.Fatal(err)
	}
	c := photoClient{t: t, handler: handler}
	form := c.request("GET", galleryPath, "staff", "", nil, 200)
	script := c.request("GET", "/assets/gallery.js", "", "", nil, 200)
	if !strings.Contains(form.Body.String(), "/assets/gallery.js") || script.Header().Get("Content-Type") != "text/javascript" || script.Body.Len() == 0 {
		t.Fatal(script)
	}
	c.cookie = form.Result().Cookies()[0]
	c.csrf = webtest.Token(t, form)
	photo := samplePNG(t, 300)
	blob, err := json.Marshal(map[string]any{"blob": photoInfo(photo)})
	if err != nil {
		t.Fatal(err)
	}
	var grant reservation
	start := c.request("POST", galleryPath+"/1/uploads", "staff", "application/json", blob, 200)
	if decodeErr := json.Unmarshal(start.Body.Bytes(), &grant); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	preview := galleryPath + "/preview/" + grant.ID
	figure, err := richtext.GalleryFigure("upload:"+grant.ID, "Green")
	if err != nil {
		t.Fatal(err)
	}
	body := "<div>" + figure + figure + "</div>"
	save := func(user, version, source string, status int) {
		t.Helper()
		data := url.Values{"version": {version}, "gallery": {source}}
		c.request("POST", galleryPath, user, "application/x-www-form-urlencoded", []byte(data.Encode()), status)
	}
	rows := func(want int) []inventory.GalleryPhoto {
		t.Helper()
		list, allErr := inventory.GalleryPhotos.Where(inventory.GalleryPhotos.ProductID.Eq(1)).All(ctx, sqlite.Wrap(b.DB))
		if allErr != nil || len(list) != want {
			t.Fatal(list, allErr)
		}
		return list
	}
	save("staff", "1", body, 422)
	if remote {
		verifyGalleryUpload(t, c, store, grant, photo, func() { save("staff", "1", body, 422) })
	} else {
		c.request("PUT", grant.Direct.URL, "", "image/png", photo, 204)
	}
	c.request("GET", preview, "staff", "", nil, 200)
	c.request("GET", preview, "other", "", nil, 404)
	save("other", "1", body, 422)
	// Even with matching revisions, a grant is specific to one product.
	if saveErr := g.Save(ctx, 2, 0, ""); saveErr != nil {
		t.Fatal(saveErr)
	}
	cross := url.Values{"version": {"1"}, "gallery": {body}}
	c.request("POST", "/products/2/gallery", "staff", "application/x-www-form-urlencoded", []byte(cross.Encode()), 422)
	primary := url.Values{"name": {"Tea"}, "photo": {grant.ID}}
	regular, err := b.Editor(make([]byte, 32), func(*http.Request, int64) string { return "staff" })
	if err != nil {
		t.Fatal(err)
	}
	ordinary := c
	ordinary.handler = regular
	ordinary.request("POST", "/products/1/photo", "staff", "application/x-www-form-urlencoded", []byte(primary.Encode()), 404)
	save("staff", "0", body, 409)
	visible = false
	c.request("GET", preview, "staff", "", nil, 404)
	save("staff", "1", body, 409)
	rows(0)
	visible = true
	// Verification happens after claiming the upload. Failure must leave
	// the original grant available for the corrected submission below.
	bad, err := richtext.GalleryFigure("invalid", "Missing")
	if err != nil {
		t.Fatal(err)
	}
	save("staff", "1", body+"<div>"+bad+"</div>", 422)
	rows(0)
	c.request("GET", preview, "staff", "", nil, 200)
	save("staff", "1", body, 303)
	row := rows(1)[0]
	if remote {
		if row.Preview == nil {
			t.Fatal("no remote thumbnail")
		}
		if _, statErr := b.Files.Stat(row.BlobKey); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatal("local file", statErr)
		}
		checkRemotePhoto(t, g, store, row, photo, 200)
	}
	save("staff", "2", body, 422)
	save("staff", "1", body, 409)
	c.request("GET", preview, "staff", "", nil, 404)
	if sweepErr := b.Sweep(ctx, time.Now().Add(time.Hour)); sweepErr != nil {
		t.Fatal(sweepErr)
	}
	product, err := inventory.Products.Find(ctx, sqlite.Wrap(b.DB), 1)
	if err != nil || product.LockVersion != 2 || strings.Contains(product.Gallery, grant.ID) {
		t.Fatal(product, err)
	}
	content, err := g.Render(ctx, product.Gallery)
	if err != nil || content.Text != "[Green][Green]" {
		t.Fatal(content, err)
	}
	link, err := g.Links.SignURL(row.AccessToken, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	c.request("GET", "/photos/"+link, "", "", nil, 200)
	save("staff", "1", "", 409)
	rows(1)
	save("staff", "2", "", 303)
	rows(0)
	if remote {
		checkRemotePhoto(t, g, store, row, photo, 404)
	}
	c.request("GET", "/photos/"+link, "", "", nil, 404)
	if err := b.Sweep(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Files.Stat(row.BlobKey); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err := inventory.ProductPhotos.Find(ctx, sqlite.Wrap(b.DB), 1); err != nil {
		t.Fatal(err)
	}
}

func TestGalleryMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "shop.sqlite")
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	m := migrate.Runner{SQLitePath: path, Sources: []fs.FS{migrations}}
	const version = 20261216060000
	if _, err := db.ExecContext(ctx, `INSERT INTO products(name,inventory_count) VALUES('Tea',1);
 INSERT INTO gallery_photos(access_token,product_id,blob_key,filename) VALUES('token',1,'key','tea.png')`); err != nil {
		t.Fatal(err)
	}
	const previews = 20261216070000
	if _, err := db.ExecContext(ctx, "UPDATE gallery_photos SET preview=x'01'"); err != nil {
		t.Fatal(err)
	}
	if err := m.Down(ctx, previews); err == nil || !strings.Contains(err.Error(), "remote_photos_must_be_empty") {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE gallery_photos SET preview=NULL"); err != nil {
		t.Fatal(err)
	}
	if err := m.Down(ctx, previews); err != nil {
		t.Fatal(err)
	}
	if err := m.Down(ctx, version); err == nil || !strings.Contains(err.Error(), "gallery_must_be_empty") {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "SELECT 1 FROM gallery_photos WHERE access_token='token'").Scan(new(int)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "DELETE FROM products WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if err := m.Down(ctx, version); err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if ok, err := inventory.GalleryPhotos.Where(inventory.GalleryPhotos.ProductID.Eq(1)).Exists(ctx, sqlite.Wrap(db)); err != nil || ok {
		t.Fatal(ok, err)
	}
}
