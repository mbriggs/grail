package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/signed"
)

func TestBrowserDirectPhoto(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	rails := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	p, reader := photoShop(t)
	editor, err := p.Editor(make([]byte, 32), func(*http.Request, int64) string { return "staff" })
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /assets/activestorage.js", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(rails, "activestorage/app/assets/javascripts/activestorage.js"))
	})
	mux.Handle("/", editor)
	server := httptest.NewServer(mux)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	browser := testcases.Node(ctx, "testdata/photo.mjs")
	browser.Env = append(browser.Environ(), "GRAIL_SHOP_URL="+server.URL)
	browser.Stdin = bytes.NewReader(samplePNG(t, 512))
	if out, browserErr := browser.CombinedOutput(); browserErr != nil {
		t.Fatalf("%v\n%s", browserErr, out)
	}
	product, err := inventory.Products.Find(ctx, sqlite.Wrap(reader.DB), 1)
	if err != nil || product.Name != "Green tea" || product.LockVersion != 4 {
		t.Fatal(product, err)
	}
}

type blobInfo struct {
	Checksum string `json:"checksum"`
	Media    string `json:"content_type"`
	Size     int64  `json:"byte_size"`
}

type reservation struct {
	ID     string `json:"signed_id"`
	Direct struct {
		Headers map[string]string
		URL     string
	} `json:"direct_upload"`
}

type photoClient struct {
	t       *testing.T
	handler http.Handler
	cookie  *http.Cookie
	csrf    string
}

func newPhotoClient(t *testing.T, p Photos) photoClient {
	h, err := p.Editor(make([]byte, 32), func(r *http.Request, _ int64) string { return r.Header.Get("Editor") })
	if err != nil {
		t.Fatal(err)
	}
	c := photoClient{t: t, handler: h}
	form := c.request("GET", "/products/1/photo", "staff", "", nil, 200)
	c.cookie = form.Result().Cookies()[0]
	c.csrf = regexp.MustCompile(`name="csrf-token" content="([^"]+)"`).FindStringSubmatch(form.Body.String())[1]
	return c
}

func (c photoClient) request(method, path, user, media string, data []byte, want int) *httptest.ResponseRecorder {
	c.t.Helper()
	r := httptest.NewRequestWithContext(c.t.Context(), method, path, bytes.NewReader(data))
	if c.cookie != nil && method == "POST" {
		r.AddCookie(c.cookie)
		r.Header.Set("X-CSRF-Token", c.csrf)
	}
	r.Header.Set("Editor", user)
	r.Header.Set("Content-Type", media)
	w := httptest.NewRecorder()
	c.handler.ServeHTTP(w, r)
	if w.Code != want {
		c.t.Errorf("%s got %d, want %d: %s", method, w.Code, want, w.Body)
	}
	return w
}

func (c photoClient) reserve(b blobInfo, want int) reservation {
	c.t.Helper()
	data, err := json.Marshal(map[string]any{"blob": b})
	if err != nil {
		c.t.Fatal(err)
	}
	w := c.request("POST", "/products/1/photo/0/uploads", "staff", "application/json", data, want)
	var result reservation
	if want == 200 {
		if got := w.Header().Get("Content-Type"); got != "application/json" {
			c.t.Fatalf("reservation type %q", got)
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.ID == "" || result.Direct.Headers["Content-Type"] != b.Media || !strings.HasPrefix(result.Direct.URL, "/uploads/") {
			c.t.Fatal(err, w.Body)
		}
	}
	return result
}

func (c photoClient) save(user, id, token string, want int) string {
	c.t.Helper()
	form := url.Values{"name": {"Tea tin"}, "photo": {token}}
	return c.request("POST", "/products/"+id+"/photo", user, "application/x-www-form-urlencoded", []byte(form.Encode()), want).Header().Get("Location")
}

func photoInfo(data []byte) blobInfo {
	sum := sha256.Sum256(data)
	return blobInfo{Size: int64(len(data)), Checksum: "sha256:" + base64.StdEncoding.EncodeToString(sum[:]), Media: "image/png"}
}

func TestPhotoReservation(t *testing.T) {
	t.Parallel()
	p, _ := photoShop(t)
	c := newPhotoClient(t, p)
	body, err := json.Marshal(map[string]any{"blob": photoInfo(samplePNG(t, 16))})
	if err != nil {
		t.Fatal(err)
	}
	const path = "/products/1/photo/0/uploads"
	post := func(path, user string, data []byte, status int) {
		t.Helper()
		c.request("POST", path, user, "application/json", data, status)
	}
	post(path, "", body, 404)
	post("/products/1/photo/-1/uploads", "staff", body, 404)
	post("/products/3/photo/0/uploads", "staff", body, 404)
	post(path, "staff", append(body, '{'), 400)
	post(path, "staff", make([]byte, 65537), 413)
	if files, err := fs.ReadDir(p.Files.FS(), "."); err != nil || len(files) != 0 {
		t.Fatal("rejected metadata reserved space", files, err)
	}
}

func TestDirectPhoto(t *testing.T) {
	t.Parallel()
	p, b := photoShop(t)
	c := newPhotoClient(t, p)
	data := samplePNG(t, 16)
	info := photoInfo(data)
	missing := c
	missing.csrf = ""
	missing.reserve(info, 403)
	for _, bad := range []blobInfo{{Size: 0, Checksum: info.Checksum, Media: info.Media}, {Size: photoLimit + 1, Checksum: info.Checksum, Media: info.Media}, {Size: info.Size, Checksum: "bogus", Media: info.Media}, {Size: info.Size, Checksum: info.Checksum, Media: "text/html"}} {
		c.reserve(bad, 422)
	}
	oversized := info
	oversized.Size++
	wrong := c.reserve(oversized, 200)
	req := httptest.NewRequestWithContext(t.Context(), "PUT", wrong.Direct.URL, bytes.NewReader(data))
	req.ContentLength = oversized.Size
	req.Header.Set("Content-Type", info.Media)
	w := httptest.NewRecorder()
	c.handler.ServeHTTP(w, req)
	if w.Code != 422 {
		t.Fatal("short upload", w.Code)
	}
	c.save("staff", "1", wrong.ID, 422)
	ticket := c.reserve(info, 200)
	target := ticket.Direct.URL
	ambiguous := httptest.NewRequestWithContext(t.Context(), "PUT", target, bytes.NewReader(data))
	ambiguous.Header.Add("Content-Type", info.Media)
	ambiguous.Header.Add("Content-Type", "image/jpeg")
	rejected := httptest.NewRecorder()
	c.handler.ServeHTTP(rejected, ambiguous)
	if rejected.Code != 422 {
		t.Fatalf("conflicting media types returned %d", rejected.Code)
	}
	c.request("PUT", target, "", info.Media, data[1:], 422)
	c.request("PUT", target, "", "image/jpeg", data, 422)
	c.request("PUT", target, "", info.Media, make([]byte, len(data)), 422)
	c.request("PUT", "/uploads/"+ticket.ID, "", info.Media, data, 404)
	c.save("staff", "1", ticket.ID, 422)
	if row, err := inventory.Products.Find(t.Context(), sqlite.Wrap(b.DB), 1); err != nil || row.Name != "Tea" || row.LockVersion != 0 {
		t.Fatal("unpublished edit", row, err)
	}
	fake := info
	fake.Media = "image/jpeg"
	c.request("PUT", c.reserve(fake, 200).Direct.URL, "", fake.Media, data, 422)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { c.request("PUT", target, "", info.Media, data, 204) })
	}
	wg.Wait()
	c.save("staff", "2", ticket.ID, 404)
	c.save("other", "1", ticket.ID, 404)
	c.save("", "1", ticket.ID, 404)
	c.save("staff", "1", strings.TrimPrefix(target, "/uploads/"), 404)
	link := c.save("staff", "1", ticket.ID, 303)
	if !strings.HasPrefix(link, "/photos/") {
		t.Fatal("missing thumbnail link")
	}
	c.save("staff", "1", ticket.ID, 409)
	c.reserve(info, 409)
	c.request("PUT", "/uploads/"+strings.TrimPrefix(link, "/photos/"), "", info.Media, data, 404)
	c.request("PUT", target, "", info.Media, data, 204)
	c.request("GET", link, "", "", nil, 200)
	if row, err := inventory.Products.Find(t.Context(), sqlite.Wrap(b.DB), 1); err != nil || row.Name != "Tea tin" || row.LockVersion != 1 {
		t.Fatal(row, err)
	}
	attachment, err := inventory.ProductPhotos.Find(t.Context(), sqlite.Wrap(b.DB), 1)
	if err != nil {
		t.Fatal(err)
	}
	original, err := p.Files.ReadFile(attachment.BlobKey + "/original")
	if err != nil || !bytes.Equal(original, data) {
		t.Fatal("original", err)
	}
}

func TestAbandonedPhoto(t *testing.T) {
	t.Parallel()
	p, b := photoShop(t)
	c := newPhotoClient(t, p)
	data := samplePNG(t, 16)
	info := photoInfo(data)
	ticket := c.reserve(info, 200)
	put, _ := signed.New[photoUpload]("catalog.photo.put", make([]byte, 32))
	edit, _ := signed.New[photoEdit]("catalog.photo.attach", make([]byte, 32))
	upload, err := put.Verify(strings.TrimPrefix(ticket.Direct.URL, "/uploads/"))
	if err != nil {
		t.Fatal(err)
	}
	claim, err := edit.Verify(ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute)
	expired, err := put.SignURL(upload, past)
	if err != nil {
		t.Fatal(err)
	}
	c.request("PUT", "/uploads/"+expired, "", info.Media, data, 404)
	c.request("PUT", ticket.Direct.URL, "", info.Media, data, 204)
	expired, err = edit.SignURL(claim, past)
	if err != nil {
		t.Fatal(err)
	}
	c.save("staff", "1", expired, 404)
	f := inventory.Products
	if _, err := f.Update(t.Context(), sqlite.Wrap(b.DB), 1, 0, f.Name.Set("Other edit")); err != nil {
		t.Fatal(err)
	}
	c.save("staff", "1", ticket.ID, 409)
	if exists, err := inventory.ProductPhotos.Exists(t.Context(), sqlite.Wrap(b.DB)); err != nil || exists {
		t.Fatal(exists, err)
	}
	if err := b.Sweep(t.Context(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	c.request("PUT", ticket.Direct.URL, "", info.Media, data, 404)
}

func TestPhotoCaptions(t *testing.T) {
	t.Parallel()
	a, b := photoShop(t)
	ctx := t.Context()
	photo := a.upload(t, 32)
	first, second := a.attach(t, 1, photo), a.attach(t, 2, photo)
	c := newPhotoClient(t, a)
	form := func(id string) url.Values {
		t.Helper()
		return url.Values{"name": {"Tea " + id}, "current": {c.currentPhoto(id)}, "product[photo_attributes][caption]": {"caption " + id}}
	}
	save := func(user, id string, values url.Values, want int) {
		t.Helper()
		c.request("POST", "/products/"+id+"/photo", user, "application/x-www-form-urlencoded", []byte(values.Encode()), want)
	}
	one, two := form("1"), form("2")
	save("other", "1", one, 404)
	save("staff", "2", one, 404)
	one["product[photo_attributes][caption]"] = []string{"first", "second"}
	save("staff", "1", one, 422)
	for _, invalid := range []string{strings.Repeat("x", 1025), "bad\x00", "bad\xff"} {
		one.Set("product[photo_attributes][caption]", invalid)
		save("staff", "1", one, 422)
	}
	one.Set("product[photo_attributes][caption]", "<b>Tea & cake</b>")
	save("staff", "1", one, 303)
	save("staff", "1", one, 409)
	save("staff", "2", two, 303)
	page := c.request("GET", "/products/1/photo", "staff", "", nil, 200).Body.String()
	if !strings.Contains(page, "&lt;b&gt;Tea &amp; cake&lt;/b&gt;") || strings.Contains(page, "<b>Tea") || strings.Contains(page, "caption 2") {
		t.Fatal(page)
	}
	stale := form("1")
	stale.Set("name", "must roll back")
	a.attach(t, 1, a.upload(t, 48))
	save("staff", "1", stale, 409)
	if row, err := inventory.Products.Find(ctx, sqlite.Wrap(b.DB), 1); err != nil || row.Name != "Tea 1" || row.LockVersion != 1 {
		t.Fatal("stale parent write", row, err)
	}
	c.request("GET", first, "", "", nil, 404)
	if err := b.Sweep(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	c.request("GET", second, "", "", nil, 200)
	page = c.request("GET", "/products/2/photo", "staff", "", nil, 200).Body.String()
	if !strings.Contains(page, "caption 2") || strings.Contains(page, "Tea &amp; cake") {
		t.Fatal(page)
	}
	remove := form("2")
	remove.Set("product[photo_attributes][_destroy]", "1")
	save("staff", "2", remove, 303)
	c.request("GET", second, "", "", nil, 404)
	if err := b.Sweep(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Files.Stat(photo.key); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("last reference retained", err)
	}
}

func TestRailsPhotoCaptions(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	p, _ := photoShop(t)
	c := newPhotoClient(t, p)
	photo := p.upload(t, 32)
	photo.Filename = "tea & coffee.png"
	var inputs [][2]string
	var got []string
	figure := regexp.MustCompile("(?s)<figure>.*?</figure>")
	for _, caption := range []string{"", "   ", "\u00a0", "Matcha 茶", "Tea & <b>cake</b>", `" onerror="invalid`, " leading and trailing "} {
		photo.Caption = caption
		p.attach(t, 1, photo)
		page := c.request("GET", "/products/1/photo", "staff", "", nil, 200)
		rendered := figure.FindString(page.Body.String())
		doc, err := richtext.Parse(rendered)
		if err != nil || doc.Text == "" {
			t.Fatal(caption, rendered, err)
		}
		inputs = append(inputs, [2]string{photo.Filename, caption})
		got = append(got, doc.Text)
	}
	in, err := json.Marshal(inputs)
	if err != nil {
		t.Fatal(err)
	}
	cmd := testcases.Ruby(t.Context(), "-I"+root+"/activesupport/lib", "-I"+root+"/actiontext/lib", "testdata/photo_caption.rb")
	cmd.Stdin = bytes.NewReader(in)
	out, err := cmd.CombinedOutput()
	var want []string
	if err != nil || json.Unmarshal(out, &want) != nil || !slices.Equal(got, want) {
		t.Fatalf("Grail %q Rails %s (%v)", got, out, err)
	}
}

func TestMissingPhotoConflict(t *testing.T) {
	req := &http.Request{PostForm: url.Values{"product[photo_attributes][id]": {"7"}}}
	if _, status := photoAttributes(req, false); status != http.StatusConflict {
		t.Fatalf("stale photo edit returned %d", status)
	}
}
